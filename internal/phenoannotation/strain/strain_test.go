package strain

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	PR "github.com/IBM/fp-go/v2/pair"
	R "github.com/IBM/fp-go/v2/record"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
)

const (
	testDepositor = "dictystocks@northwestern.edu"
	testSpecies   = "Dictyostelium discoideum"
	testCuratorA  = "robert-dodson@northwestern.edu"
	testCuratorB  = "pfey@northwestern.edu"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func force[A any](ioe IOE.IOEither[error, A]) (A, error) { return E.UnwrapError(ioe()) }

func writeCSVFixture(t *testing.T, path string, rows [][]string) {
	t.Helper()
	f, err := os.Create(path)
	check(t, err)
	check(t, csv.NewWriter(f).WriteAll(rows))
	check(t, f.Close())
}

func baseState(input string) State {
	var s State
	s.Context = context.Background()
	s.Options.Input = input
	s.Logger = slog.Default()
	s.Options.AnnoHost = "127.0.0.1"
	s.Options.AnnoPort = "9561"
	s.Options.InputSource = "folder"
	s.Options.StockHost = "127.0.0.1"
	s.Options.StockPort = "9560"
	s.Options.Depositor = testDepositor
	s.Options.Species = testSpecies
	return s
}

var recordHeader = A.From(
	"strain_id",
	"descriptor",
	"pheno_id",
	"assay_id",
	"env_id",
	"note",
	"pmid",
	"assigned_by",
)

type ctxKey struct{}

type trackedReader struct {
	io.Reader
	store *stubObjectStore
}

func (r *trackedReader) Close() error {
	r.store.closed++
	return nil
}

type stubObjectStore struct {
	closed  int
	objects map[string][]byte
	putKeys []string
	ctxVals []any
	statErr error
}

func (s *stubObjectStore) ObjectExists(ctx context.Context, bucket, key string) (bool, error) {
	s.ctxVals = append(s.ctxVals, ctx.Value(ctxKey{}))
	if s.statErr != nil {
		return false, s.statErr
	}
	_, ok := s.objects[bucket+"/"+key]
	return ok, nil
}

func (s *stubObjectStore) OpenObject(
	ctx context.Context,
	bucket, key string,
) (io.ReadCloser, error) {
	s.ctxVals = append(s.ctxVals, ctx.Value(ctxKey{}))
	data, ok := s.objects[bucket+"/"+key]
	if !ok {
		return nil, fmt.Errorf("missing object %s/%s", bucket, key)
	}
	var stream trackedReader
	stream.Reader = bytes.NewReader(data)
	stream.store = s
	return &stream, nil
}

func (s *stubObjectStore) PutObject(
	ctx context.Context,
	bucket, key string,
	data []byte,
) error {
	s.ctxVals = append(s.ctxVals, ctx.Value(ctxKey{}))
	s.objects[bucket+"/"+key] = slices.Clone(data)
	s.putKeys = append(s.putKeys, bucket+"/"+key)
	return nil
}

type stubStockClient struct {
	pb.StockServiceClient
	mu       sync.Mutex
	requests []*pb.NewStrain
	handler  func(ctx context.Context, req *pb.NewStrain, call int) (*pb.Strain, error)
}

func (c *stubStockClient) CreateStrain(
	ctx context.Context,
	in *pb.NewStrain,
	_ ...grpc.CallOption,
) (*pb.Strain, error) {
	c.mu.Lock()
	call := len(c.requests) + 1
	c.requests = append(c.requests, in)
	fn := c.handler
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, in, call)
	}
	return &pb.Strain{
		Data: &pb.Strain_Data{
			Type: strainResourceType,
			Id:   fmt.Sprintf("DBS%07d", call),
		},
	}, nil
}

type fakeStockServer struct {
	pb.UnimplementedStockServiceServer
	mu             sync.Mutex
	requests       []*pb.NewStrain
	failOn         int
	annotations    []*anno.NewPhenotype
	failAnnotation bool
	mixedOutcomes  bool
}

func (s *fakeStockServer) CreateStrain(
	_ context.Context,
	in *pb.NewStrain,
) (*pb.Strain, error) {
	if err := in.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	call := len(s.requests) + 1
	s.requests = append(s.requests, in)
	if s.failOn > 0 && call == s.failOn {
		return nil, status.Error(codes.Internal, "injected create failure")
	}
	return &pb.Strain{
		Data: &pb.Strain_Data{
			Type: strainResourceType,
			Id:   fmt.Sprintf("DBS%07d", call),
		},
	}, nil
}

type connCloseTracker struct {
	once   sync.Once
	closed chan struct{}
}

func newConnCloseTracker() *connCloseTracker {
	return &connCloseTracker{closed: make(chan struct{})}
}

func (*connCloseTracker) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}

func (*connCloseTracker) HandleRPC(context.Context, stats.RPCStats) {}

func (*connCloseTracker) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

func (c *connCloseTracker) HandleConn(_ context.Context, s stats.ConnStats) {
	if _, ok := s.(*stats.ConnEnd); ok {
		c.once.Do(func() { close(c.closed) })
	}
}

type annotationServer struct {
	anno.UnimplementedTaggedAnnotationServiceServer
	stock *fakeStockServer
}

func (a *annotationServer) CreatePhenotype(
	_ context.Context,
	req *anno.NewPhenotype,
) (*anno.TaggedAnnotationGroup, error) {
	s := a.stock
	s.mu.Lock()
	defer s.mu.Unlock()
	s.annotations = append(s.annotations, req)
	if s.failAnnotation {
		return nil, status.Error(codes.Internal, "annotation failed")
	}
	if len(s.requests) != 1 && len(s.annotations) < 3 {
		return nil, status.Error(codes.Internal, "strain created out of order")
	}
	if s.mixedOutcomes {
		switch len(s.annotations) {
		case 1:
			return nil, status.Error(codes.AlreadyExists, "duplicate")
		case 2:
			return nil, status.Error(codes.NotFound, "obsolete")
		}
	}
	return new(anno.TaggedAnnotationGroup), nil
}

func startFakeGRPCServer(
	t *testing.T,
	srv *fakeStockServer,
	opts ...grpc.ServerOption,
) (string, string) {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	check(t, err)
	gs := grpc.NewServer(opts...)
	pb.RegisterStockServiceServer(gs, srv)
	var annotation annotationServer
	annotation.stock = srv
	anno.RegisterTaggedAnnotationServiceServer(gs, &annotation)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gs.Serve(lis)
	}()
	t.Cleanup(func() {
		gs.Stop()
		<-done
	})
	host, port, err := net.SplitHostPort(lis.Addr().String())
	check(t, err)
	return host, port
}

func buildBinary(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "phenoannotation")
	out, err := exec.Command("go", "build", "-o", bin, "../../../cmd/phenoannotation").
		CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	return bin
}

func invokeEnv(t *testing.T, env []string, bin string, want int, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	buf, err := cmd.CombinedOutput()
	code := 0
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exit.ExitCode()
	} else {
		check(t, err)
	}
	if code != want {
		t.Fatalf("exit=%d want=%d: %s", code, want, buf)
	}
	return string(buf)
}

func TestBucketRequirements(t *testing.T) {
	bucket := bucketState("new-strain.csv")
	cases := []struct {
		name string
		st   State
		want error
	}{
		{"missing port", F.Pipe1(bucket, stateS3Port.Set("")), errS3Spec},
		{"missing access key", F.Pipe1(bucket, stateAccessKey.Set("")), errS3Spec},
		{"missing secret key", F.Pipe1(bucket, stateSecretKey.Set("")), errS3Spec},
		{"missing batch", F.Pipe1(bucket, stateBatch.Set("")), errMissingBatch},
		{
			"input with dir",
			bucketState("pheno_normalize/new-strain.csv"),
			errBucketName,
		},
		{"dotdot input", bucketState(".."), errBucketName},
	}
	for _, tc := range cases {
		if _, err := force(EnsureStore(tc.st)); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, err, tc.want)
		}
	}
}

func bucketState(input string) State {
	st := baseState(input)
	st.Options.InputSource = sourceBucket
	st.Options.S3Bucket = "dictybase"
	st.Options.S3BucketPath = "import/data/phenoannotation"
	st.Options.Batch = "2026-12-rdodson"
	st.Options.S3Server = "minio"
	st.Options.S3ServerPort = "9000"
	st.Options.AccessKey = "key"
	st.Options.SecretKey = "secret"
	return st
}

func TestBucketModeRead(t *testing.T) {
	store := &stubObjectStore{
		objects: map[string][]byte{
			"dictybase/import/data/phenoannotation/2026-12-rdodson/new-strain.csv": []byte(
				"extra,descriptor,strain_id,pheno_id,assay_id,env_id,note,pmid,assigned_by" +
					"\nignored,wasA-,,DDPHENO:0000151,,,,37010470," + testCuratorA + "\n",
			),
		},
	}
	st := bucketState("new-strain.csv")
	st.Context = context.WithValue(context.Background(), ctxKey{}, "run-ctx")
	st.Store = store

	ensured, err := force(EnsureStore(st))
	check(t, err)
	st.Store = ensured
	groups, err := force(ReadInput(st))
	check(t, err)
	if len(groups) != 1 || len(groups["wasA-"]) != 1 || groups["wasA-"][0].Descriptor != "wasA-" {
		t.Fatalf("unexpected bucket groups: %+v", groups)
	}
	if store.closed != 1 {
		t.Fatal("input stream was not closed")
	}
	if len(store.putKeys) != 0 {
		t.Fatal("unexpected write")
	}
	if !slices.Equal(store.ctxVals, []any{"run-ctx"}) {
		t.Fatalf("store did not receive the run context: %v", store.ctxVals)
	}
	store.objects["dictybase/import/data/phenoannotation/2026-12-rdodson/new-strain.csv"] = []byte(
		"descriptor\nwasA-\n",
	)
	if _, err = force(ReadInput(st)); err == nil || store.closed != 2 {
		t.Fatalf("expected SQL error and closed stream: %v, closes=%d", err, store.closed)
	}
}

func TestEnsureStoreAndMissingStore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := bucketState("new-strain.csv")
	cancelled.Context = ctx
	if _, err := force(EnsureStore(cancelled)); !errors.Is(err, context.Canceled) {
		t.Fatalf("EnsureStore on cancelled context: got %v", err)
	}

	gotStore, err := force(EnsureStore(bucketState("new-strain.csv")))
	check(t, err)
	if gotStore == nil {
		t.Fatal("EnsureStore did not return store")
	}
	folderStore, err := force(EnsureStore(baseState("in.csv")))
	check(t, err)
	if folderStore != nil {
		t.Fatalf("folder mode returned store %T", folderStore)
	}

	noStore := bucketState("new-strain.csv")
	if _, err := force(ReadInput(noStore)); !errors.Is(err, errNoStore) {
		t.Fatalf("ReadInput without store: got %v want %v", err, errNoStore)
	}
}

func TestPhenotypeDigits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.csv")
	header := strings.Join(recordHeader, ",") + "\n"
	data := header + ",a,DDPHENO:1,,,hello,1," + testCuratorA + "\n,b,DDPHENO:123456789,,,,2," + testCuratorA + "\n"
	check(t, os.WriteFile(path, []byte(data), 0o600))
	groups, err := force(ReadInput(baseState(path)))
	check(t, err)
	if len(groups) != 2 || groups["a"][0].Note != "hello" ||
		groups["b"][0].PhenoID != "DDPHENO:123456789" {
		t.Fatal(groups)
	}
	data = header + ",a,DDPHENO:,,,,1,x\n,b,DDPHENO:abc,,,,1,x\n,c,DDPHENO:1,,,,0,x\n,d,DDPHENO:2,,,,1,x\n"
	check(t, os.WriteFile(path, []byte(data), 0o600))
	var logBuf bytes.Buffer
	st := baseState(path)
	st.Logger = slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}))
	_, err = force(ReadInput(st))
	if err == nil || !strings.Contains(err.Error(), "4 invalid row(s)") {
		t.Fatalf("expected 4 invalid row(s) error, got %v", err)
	}
	if strings.Contains(err.Error(), "invalid pheno_id") {
		t.Fatalf("row errors must only be emitted via logger, got %v", err)
	}
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 error log lines, got %d:\n%s", len(lines), logBuf.String())
	}
	requireLines(
		t,
		logBuf.String(),
		`"level":"ERROR"`,
		"invalid pheno_id DDPHENO:",
		"invalid pheno_id DDPHENO:abc",
		"invalid pmid 0",
		"invalid assigned_by",
	)
}

func TestReadInputValidation(t *testing.T) { //nolint:funlen
	dir := t.TempDir()
	hdr := strings.Join(recordHeader, ",")
	cases := []struct {
		name      string
		content   string
		wantErr   string
		wantLog   string
		wantLines int
	}{
		{
			"bad phenotype",
			hdr + "\n,wasA-,invalid,,,,37010470," + testCuratorA + "\n",
			"1 invalid row(s)",
			"invalid pheno_id",
			1,
		},
		{"empty file", "", "empty CSV data", "", 0},
		{"wrong header", "a,b,c\n1,2,3\n", "no such column", "", 0},
		{"no data rows", hdr + "\n", errEmptyInput.Error(), "", 0},
		{"wrong column count", hdr + "\n,wasA-,DDPHENO:0000001\n", "column count mismatch", "", 0},
		{
			"non-empty strain_id",
			hdr + "\nDBS0000001,wasA-,DDPHENO:0000001,,,,37010470," + testCuratorA + "\n",
			"1 invalid row(s)",
			"strain_id must be empty",
			1,
		},
		{
			"blank descriptor",
			hdr + "\n,   ,DDPHENO:0000001,,,,37010470," + testCuratorA + "\n",
			"1 invalid row(s)",
			"missing descriptor",
			1,
		},
		{
			"invalid pmid",
			hdr + "\n,wasA-,DDPHENO:0000001,,,,0," + testCuratorA + "\n",
			"1 invalid row(s)",
			"invalid pmid",
			1,
		},
		{
			"invalid curator",
			hdr + "\n,wasA-,DDPHENO:0000001,,,,37010470,not-email\n",
			"1 invalid row(s)",
			"invalid assigned_by",
			1,
		},
		{
			"conflicting curators",
			hdr + "\n,cpnC-,DDPHENO:0000001,,,,38378453," + testCuratorA +
				"\n,cpnC-,DDPHENO:0000002,,,,38378453," + testCuratorB + "\n",
			"2 invalid row(s)",
			"conflicting assigned_by values:",
			2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".csv")
			check(t, os.WriteFile(path, []byte(tc.content), 0o600))
			var logBuf bytes.Buffer
			st := baseState(path)
			st.Logger = slog.New(
				slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}),
			)
			_, err := force(ReadInput(st))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want substring %q", err, tc.wantErr)
			}
			if tc.wantLog != "" {
				if strings.Contains(err.Error(), tc.wantLog) {
					t.Fatalf("row error leaked into returned error: %v", err)
				}
				lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
				if len(lines) != tc.wantLines || !strings.Contains(lines[0], `"level":"ERROR"`) ||
					!strings.Contains(lines[0], tc.wantLog) {
					t.Fatalf(
						"got log %q, want %d ERROR line(s) with %q",
						logBuf.String(),
						tc.wantLines,
						tc.wantLog,
					)
				}
			}
		})
	}
}

func TestNewStrainRequestAndValidation(t *testing.T) {
	opts := Options{
		Depositor:      testDepositor,
		Species:        testSpecies,
		StrainProperty: "REMI-seq",
	}
	desc := "[act15]:GFP:trafE(1-19,44-445)"
	group := PR.MakePair(desc, []Record{
		{Descriptor: desc, PMID: "37070811", AssignedBy: testCuratorA},
		{Descriptor: desc, PMID: "12345678", AssignedBy: testCuratorA},
		{Descriptor: desc, PMID: "37070811", AssignedBy: testCuratorA},
	})
	req := newStrainRequest(opts, group)
	check(t, req.Validate())
	attrs := req.GetData().GetAttributes()
	if req.GetData().GetType() != strainResourceType ||
		attrs.GetCreatedBy() != testCuratorA ||
		attrs.GetUpdatedBy() != testCuratorA ||
		attrs.GetDepositor() != testDepositor ||
		attrs.GetLabel() != desc ||
		attrs.GetSpecies() != testSpecies ||
		!slices.Equal(attrs.GetPublications(), []string{"37070811", "12345678"}) ||
		attrs.GetDictyStrainProperty() != "REMI-seq" {
		t.Fatalf("unexpected request: %+v", req)
	}
}

func TestCreateStrainsErrorsAndCancellation(t *testing.T) {
	for i, resp := range []*pb.Strain{
		nil,
		{},
		{Data: &pb.Strain_Data{Id: ""}},
		{Data: &pb.Strain_Data{Id: "INVALID"}},
	} {
		st := baseState("in.csv")
		st.Client = &stubStockClient{
			handler: func(_ context.Context, _ *pb.NewStrain, _ int) (*pb.Strain, error) {
				return resp, nil
			},
		}
		st.Groups = R.Record[string, []Record]{
			"wasA-": {{Descriptor: "wasA-", AssignedBy: testCuratorA, PMID: "1"}},
		}
		if _, err := force(CreateStrains(st)); !errors.Is(err, errBadResponse) {
			t.Fatalf("case %d: got %v want %v", i, err, errBadResponse)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	client := &stubStockClient{
		handler: func(_ context.Context, _ *pb.NewStrain, call int) (*pb.Strain, error) {
			if call == 1 {
				cancel()
			}
			return &pb.Strain{Data: &pb.Strain_Data{Id: fmt.Sprintf("DBS%07d", call)}}, nil
		},
	}
	st := baseState("in.csv")
	st.Context = ctx
	st.Client = client
	st.Groups = R.Record[string, []Record]{
		"first-":  {{Descriptor: "first-", AssignedBy: testCuratorA, PMID: "1"}},
		"second-": {{Descriptor: "second-", AssignedBy: testCuratorA, PMID: "2"}},
	}
	if _, err := force(CreateStrains(st)); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v want context.Canceled", err)
	}
	if len(client.requests) != 1 {
		t.Fatalf("expected stop after 1 RPC on cancel, got %d", len(client.requests))
	}
}

func requireConnClosed(t *testing.T, label string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s gRPC connection was not closed", label)
	}
}

func TestWithConnectionsClosesBothConns(t *testing.T) {
	stockTracker := newConnCloseTracker()
	annoTracker := newConnCloseTracker()
	srv := &fakeStockServer{}
	stockHost, stockPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(stockTracker))
	annoHost, annoPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(annoTracker))

	st := baseState("in.csv")
	st.Options.StockHost = stockHost
	st.Options.StockPort = stockPort
	st.Options.AnnoHost = annoHost
	st.Options.AnnoPort = annoPort
	st.Groups = R.Record[string, []Record]{
		"wasA-": {{Descriptor: "wasA-", AssignedBy: testCuratorA, PMID: "37010470"}},
	}
	created, err := force(WithConnections(CreateStrains, st))
	check(t, err)
	if len(created) != 1 || created[0].StrainID != "DBS0000001" {
		t.Fatalf("unexpected created: %+v", created)
	}
	requireConnClosed(t, "stock", stockTracker.closed)
	requireConnClosed(t, "annotation", annoTracker.closed)
}

func TestWithConnectionsClosesBothConnsOnError(t *testing.T) {
	stockTracker := newConnCloseTracker()
	annoTracker := newConnCloseTracker()
	srv := &fakeStockServer{failAnnotation: true}
	stockHost, stockPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(stockTracker))
	annoHost, annoPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(annoTracker))

	st := baseState("in.csv")
	st.Options.StockHost = stockHost
	st.Options.StockPort = stockPort
	st.Options.AnnoHost = annoHost
	st.Options.AnnoPort = annoPort
	st.Groups = R.Record[string, []Record]{
		"wasA-": {{Descriptor: "wasA-", AssignedBy: testCuratorA, PMID: "37010470"}},
	}
	if _, err := force(WithConnections(CreateStrains, st)); err == nil {
		t.Fatal("expected error from CreateStrains")
	}
	requireConnClosed(t, "stock", stockTracker.closed)
	requireConnClosed(t, "annotation", annoTracker.closed)
}

func serviceEnv(host, port string) []string {
	return A.From(
		"STOCK_API_SERVICE_HOST="+host,
		"STOCK_API_SERVICE_PORT="+port,
		"ANNOTATION_API_SERVICE_HOST="+host,
		"ANNOTATION_API_SERVICE_PORT="+port,
	)
}

func TestProcess(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	srv := &fakeStockServer{}
	host, port := startFakeGRPCServer(t, srv)

	inPath := filepath.Join(dir, "new-strain.csv")
	writeProcessFixture(t, inPath)
	orig, err := os.ReadFile(inPath)
	check(t, err)

	msg := invokeEnv(
		t,
		serviceEnv(host, port),
		bin,
		0,
		"create-strains",
		"--input", inPath,
	)
	requireLines(
		t,
		msg,
		`"strain_id":"DBS0000001","descriptor":"cpnC-"`,
		`"strain_id":"DBS0000002"`,
		`"strains":2,"rows":3,"created":3,"skipped":0,"obsolete":0`,
	)
	if strings.Count(msg, "\n") != 3 {
		t.Fatalf("unexpected logs: %s", msg)
	}
	after, err := os.ReadFile(inPath)
	check(t, err)
	if !slices.Equal(orig, after) {
		t.Fatal("input CSV was modified")
	}
	if len(srv.annotations) != 3 {
		t.Fatalf("got %d annotations", len(srv.annotations))
	}
	first := srv.annotations[0].GetData().GetAttributes()
	if first.GetEntryId() != "DBS0000001" || first.GetPhenotype() != "DDPHENO_0000149" ||
		first.GetNote() != "note 1" ||
		srv.annotations[1].GetData().GetAttributes().GetEntryId() != "DBS0000001" ||
		srv.annotations[2].GetData().GetAttributes().GetEntryId() != "DBS0000002" {
		t.Fatal(srv.annotations)
	}
	if len(srv.requests) != 2 {
		t.Fatalf("expected 2 CreateStrain RPCs, got %d", len(srv.requests))
	}
}

func TestProcessLogging(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	input := filepath.Join(dir, "new-strain.csv")
	logPath := filepath.Join(dir, "batch.log")
	writeProcessFixture(t, input)
	srv := new(fakeStockServer)
	srv.mixedOutcomes = true
	host, port := startFakeGRPCServer(t, srv)
	env := serviceEnv(host, port)
	alias := filepath.Join(dir, "alias")
	check(t, os.Link(input, alias))
	requireLines(
		t,
		invokeEnv(t, env, bin, 1, "create-strains", "--input", input, "--log-file", alias),
		"must differ",
	)
	msg := invokeEnv(t, env, bin, 0, "create-strains", "--input", input, "--log-file", logPath)
	data, err := os.ReadFile(logPath)
	check(t, err)
	requireLines(t, msg, `"created":1,"skipped":1,"obsolete":1`)
	if string(data) != msg || strings.Count(msg, "\n") != 3 {
		t.Fatalf("file %q stderr %q", data, msg)
	}
	host, port = startFakeGRPCServer(t, new(fakeStockServer))
	quiet := invokeEnv(
		t,
		serviceEnv(host, port),
		bin,
		0,
		"create-strains",
		"--input",
		input,
		"--log-level",
		"warn",
	)
	if quiet != "" {
		t.Fatalf("unexpected output: %s", quiet)
	}
}

// writeProcessFixture writes three rows with two unique descriptors.
func writeProcessFixture(t *testing.T, path string) {
	t.Helper()
	writeCSVFixture(t, path, [][]string{
		recordHeader,
		{
			"",
			"cpnC-",
			"DDPHENO:0000149",
			"DDASSAY:0000007",
			"DDENVIR:0000002",
			"note 1",
			"38378453",
			testCuratorA,
		},
		{
			"",
			"[act15]:GFP:trafE(1-19,44-445)",
			"DDPHENO:0001393",
			"DDASSAY:0000041",
			"",
			"note 2",
			"37070811",
			testCuratorA,
		},
		{"", "cpnC-", "DDPHENO:0000483", "", "DDENVIR:0000026", "note 3", "38378453", testCuratorA},
	})
}

func TestProcessStopsOnRPCFailure(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	inPath := filepath.Join(dir, "new-strain.csv")
	writeProcessFixture(t, inPath)
	failSrv := &fakeStockServer{failOn: 2}
	fHost, fPort := startFakeGRPCServer(t, failSrv)
	failMsg := invokeEnv(
		t,
		serviceEnv(fHost, fPort),
		bin,
		1,
		"create-strains",
		"--input",
		inPath,
		"--log-format",
		"text",
	)
	requireLines(t, failMsg, "strain_id=DBS0000001", "descriptor=cpnC-")
	srv := new(fakeStockServer)
	srv.failAnnotation = true
	host, port := startFakeGRPCServer(t, srv)
	msg := invokeEnv(t, serviceEnv(host, port), bin, 1, "create-strains", "--input", inPath)
	requireLines(t, msg, "DBS0000001", "annotation failed")
	if len(srv.requests) != 1 || len(srv.annotations) != 1 ||
		strings.Contains(msg, "batch complete") {
		t.Fatal(msg)
	}
}

func requireLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out, line) {
			t.Fatalf("missing log line %q in %q", line, out)
		}
	}
}

func TestFlagValidation(t *testing.T) {
	bin := buildBinary(t, t.TempDir())
	env := serviceEnv("localhost", "9560")
	for _, tc := range []struct{ flag, value, want string }{
		{"--annotation-grpc-host", " ", "cannot be blank"},
		{"--stock-grpc-port", "65536", "expected port"},
		{"--log-level", "trace", "expected debug"},
		{"--log-format", "csv", "expected json"},
		{"--input-source", "remote", "expected folder"},
		{"--species", " ", "cannot be blank"},
		{"--input", " ", "cannot be blank"},
		{"--depositor", "bad", "missing '@'"},
		{"--s3-bucket-path", " ", "cannot be blank"},
		{"--batch", "../a", "invalid batch"},
	} {
		msg := invokeEnv(t, env, bin, 1, "create-strains", tc.flag, tc.value)
		requireLines(t, msg, tc.want)
	}
	msg := invokeEnv(t, serviceEnv(" ", "9560"), bin, 1, "create-strains")
	requireLines(t, msg, "cannot be blank")
}

func TestProcessRejectsBeforeRPC(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	srv := &fakeStockServer{}
	host, port := startFakeGRPCServer(t, srv)
	env := serviceEnv(host, port)

	good := filepath.Join(dir, "good.csv")
	writeCSVFixture(t, good, [][]string{
		recordHeader,
		{"", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCuratorA},
	})
	malformed := filepath.Join(dir, "malformed.csv")
	writeCSVFixture(t, malformed, [][]string{
		recordHeader,
		{"", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCuratorA},
		{"", "cpnC-", "DDPHENO:0000149", "", "", "", "0", testCuratorA},
	})
	conflict := filepath.Join(dir, "conflict.csv")
	writeCSVFixture(t, conflict, [][]string{
		recordHeader,
		{"", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCuratorA},
		{"", "wasA-", "DDPHENO:0000152", "", "", "", "37010470", testCuratorB},
	})
	orig, err := os.ReadFile(good)
	check(t, err)

	cases := []struct {
		name, in, want string
	}{
		{"malformed row", malformed, "invalid pmid"},
		{"conflicting curators", conflict, "conflicting assigned_by"},
	}
	for _, tc := range cases {
		msg := invokeEnv(t, env, bin, 1, "create-strains", "--input", tc.in)
		if !strings.Contains(msg, tc.want) {
			t.Fatalf("%s: unexpected message %q", tc.name, msg)
		}
	}
	if len(srv.requests) != 0 {
		t.Fatalf("expected 0 CreateStrain RPCs, got %d", len(srv.requests))
	}
	after, err := os.ReadFile(good)
	check(t, err)
	if !slices.Equal(orig, after) {
		t.Fatal("input CSV was modified")
	}
}

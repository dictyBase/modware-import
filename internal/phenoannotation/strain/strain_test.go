package strain

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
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

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()
	f, err := os.Open(path)
	check(t, err)
	records, err := csv.NewReader(f).ReadAll()
	check(t, err)
	check(t, f.Close())
	return records
}

func baseState(input, out string) State {
	var s State
	s.Context = context.Background()
	s.Options.Input = input
	s.Options.Out = out
	s.Options.InputSource = sourceFolder
	s.Options.StockHost = "127.0.0.1"
	s.Options.StockPort = "9560"
	s.Options.Depositor = testDepositor
	s.Options.Species = testSpecies
	return s
}

type ctxKey struct{}

type stubObjectStore struct {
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

func (s *stubObjectStore) GetObject(ctx context.Context, bucket, key string) ([]byte, error) {
	s.ctxVals = append(s.ctxVals, ctx.Value(ctxKey{}))
	data, ok := s.objects[bucket+"/"+key]
	if !ok {
		return nil, fmt.Errorf("missing object %s/%s", bucket, key)
	}
	return data, nil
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
	mu       sync.Mutex
	requests []*pb.NewStrain
	failOn   int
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

func TestCSVColumns(t *testing.T) {
	if len(recordHeader) != len(recordFields(Record{})) {
		t.Fatal("record header and fields differ")
	}
}

func TestValidOptions(t *testing.T) {
	ok := baseState("in.csv", "out.csv")
	if E.IsLeft(Valid(ok)) {
		t.Fatal("valid options rejected")
	}
	bucket := bucketState("new-strain.csv", "created-strain.csv")
	_, err := E.UnwrapError(Valid(bucket))
	check(t, err)

	cases := []struct {
		name string
		st   State
		want error
	}{
		{"blank input", stateInput.Set("  ")(ok), errSpec},
		{"blank out", stateOut.Set("")(ok), errSpec},
		{"blank host", stateHost.Set("\t")(ok), errSpec},
		{"blank port", statePort.Set(" ")(ok), errSpec},
		{"blank depositor", stateDepositor.Set("")(ok), errSpec},
		{"blank species", stateSpecies.Set("   ")(ok), errSpec},
		{"bad depositor", stateDepositor.Set("bad")(ok), errBadDepositor},
		{"same path", stateOut.Set("./in.csv")(ok), errSamePath},
		{"bad source", stateInputSource.Set("ftp")(ok), errBadSource},
		{"missing S3 options", stateInputSource.Set(sourceBucket)(ok), errS3Spec},
		{"missing S3 out path", stateS3OutPath.Set("")(bucket), errS3Spec},
		{
			"input with dir",
			bucketState("pheno_normalize/new-strain.csv", "created-strain.csv"),
			errBucketName,
		},
		{"out with dir", bucketState("new-strain.csv", "out/created-strain.csv"), errBucketName},
		{"dotdot input", bucketState("..", "created-strain.csv"), errBucketName},
		{"dot out", bucketState("new-strain.csv", "."), errBucketName},
	}
	for _, tc := range cases {
		if _, err := E.UnwrapError(Valid(tc.st)); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, err, tc.want)
		}
	}
}

func TestValidBatch(t *testing.T) {
	bucket := bucketState("new-strain.csv", "created-strain.csv")
	for _, batch := range []string{"", ".", "..", "a/b", "../x", " x", "x y"} {
		if _, err := E.UnwrapError(Valid(stateBatch.Set(batch)(bucket))); !errors.Is(
			err,
			errBadBatch,
		) {
			t.Fatalf("batch %q: got %v want %v", batch, err, errBadBatch)
		}
	}
	if _, err := E.UnwrapError(Valid(stateBatch.Set("2026-12-rdodson")(bucket))); err != nil {
		t.Fatalf("valid batch rejected: %v", err)
	}
	folder := baseState("in.csv", "out.csv")
	folder.Options.Batch = ""
	if _, err := E.UnwrapError(Valid(folder)); err != nil {
		t.Fatalf("folder mode with blank batch rejected: %v", err)
	}
}

func bucketState(input, out string) State {
	st := baseState(input, out)
	st.Options.InputSource = sourceBucket
	st.Options.S3Bucket = "dictybase"
	st.Options.S3BucketPath = "import/data/phenoannotation"
	st.Options.Batch = "2026-12-rdodson"
	st.Options.S3OutPath = "export/data/phenoannotation"
	st.Options.S3Server = "minio"
	st.Options.S3ServerPort = "9000"
	st.Options.AccessKey = "key"
	st.Options.SecretKey = "secret"
	return st
}

func TestBucketModeReadAndPublish(t *testing.T) {
	store := &stubObjectStore{
		objects: map[string][]byte{
			"dictybase/import/data/phenoannotation/2026-12-rdodson/new-strain.csv": []byte(
				strings.Join(recordHeader, ",") +
					"\n,wasA-,DDPHENO:0000151,,,,37010470," + testCuratorA + "\n",
			),
		},
	}
	st := bucketState("new-strain.csv", "created-strain.csv")
	st.Context = context.WithValue(context.Background(), ctxKey{}, "run-ctx")
	st.Store = store

	_, err := E.UnwrapError(Valid(st))
	check(t, err)
	st, err = force(EnsureStore(st))
	check(t, err)
	rows, err := force(ReadInput(st))
	check(t, err)
	if len(rows) != 1 || rows[0].Descriptor != "wasA-" {
		t.Fatalf("unexpected bucket rows: %+v", rows)
	}
	st.Rows = rows
	st.Created = []Created{{Descriptor: "wasA-", StrainID: "DBS0000001"}}
	st, err = E.UnwrapError(ResolveRows(st))
	check(t, err)
	_, err = force(Publish(st))
	check(t, err)

	wantKey := "dictybase/export/data/phenoannotation/2026-12-rdodson/created-strain.csv"
	if !slices.Equal(store.putKeys, []string{wantKey}) {
		t.Fatalf("putKeys = %v, want [%s]", store.putKeys, wantKey)
	}
	if !strings.Contains(string(store.objects[wantKey]), "DBS0000001,wasA-") {
		t.Fatalf("unexpected S3 output: %q", string(store.objects[wantKey]))
	}
	if !slices.Equal(store.ctxVals, []any{"run-ctx", "run-ctx"}) {
		t.Fatalf("store did not receive the run context: %v", store.ctxVals)
	}
}

func TestEnsureStoreAndMissingStore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := bucketState("new-strain.csv", "created-strain.csv")
	cancelled.Context = ctx
	if _, err := force(EnsureStore(cancelled)); !errors.Is(err, context.Canceled) {
		t.Fatalf("EnsureStore on cancelled context: got %v", err)
	}

	st, err := force(EnsureStore(bucketState("new-strain.csv", "created-strain.csv")))
	check(t, err)
	if _, ok := st.Store.(minioStore); !ok {
		t.Fatalf("EnsureStore attached %T, want minioStore", st.Store)
	}
	folder, err := force(EnsureStore(baseState("in.csv", "out.csv")))
	check(t, err)
	if folder.Store != nil {
		t.Fatalf("folder mode attached store %T", folder.Store)
	}

	noStore := bucketState("new-strain.csv", "created-strain.csv")
	if _, err := force(ReadInput(noStore)); !errors.Is(err, errNoStore) {
		t.Fatalf("ReadInput without store: got %v want %v", err, errNoStore)
	}
	if _, err := force(Publish(noStore)); !errors.Is(err, errNoStore) {
		t.Fatalf("Publish without store: got %v want %v", err, errNoStore)
	}
}

// slowS3 answers bucket-location lookups at once and holds every object
// request until the client cancels, the test releases it, or 4 seconds pass.
type slowS3 struct{ release chan struct{} }

func (s slowS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("location") {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(
			w,
			`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`,
		)
		return
	}
	select {
	case <-r.Context().Done():
	case <-s.release:
	case <-time.After(4 * time.Second):
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestMinioStoreHonorsContext(t *testing.T) {
	handler := slowS3{release: make(chan struct{})}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(handler.release) })
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	check(t, err)
	st := bucketState("new-strain.csv", "created-strain.csv")
	st.Options.S3Server = host
	st.Options.S3ServerPort = port
	st, err = force(EnsureStore(st))
	check(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelRead()
	start := time.Now()
	_, err = force(ReadInput(stateL.Context.Set(readCtx)(st)))
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("GetObject ignored context: err=%v elapsed=%s", err, time.Since(start))
	}

	putCtx, cancelPut := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelPut()
	start = time.Now()
	_, err = force(Publish(stateL.Context.Set(putCtx)(st)))
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("PutObject ignored context: err=%v elapsed=%s", err, time.Since(start))
	}

	statCtx, cancelStat := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelStat()
	start = time.Now()
	_, err = force(RejectExistingOut(stateL.Context.Set(statCtx)(st)))
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("ObjectExists ignored context: err=%v elapsed=%s", err, time.Since(start))
	}
}

func TestRejectExistingOut(t *testing.T) {
	outKey := "dictybase/export/data/phenoannotation/2026-12-rdodson/created-strain.csv"
	existing := bucketState("new-strain.csv", "created-strain.csv")
	existing.Store = &stubObjectStore{
		objects: map[string][]byte{outKey: []byte("existing")},
	}
	if _, err := force(RejectExistingOut(existing)); !errors.Is(err, errOutExists) ||
		!strings.Contains(err.Error(), outKey) {
		t.Fatalf("existing out: got %v want %v with %q", err, errOutExists, outKey)
	}

	absent := bucketState("new-strain.csv", "created-strain.csv")
	absent.Store = &stubObjectStore{objects: map[string][]byte{}}
	if _, err := force(RejectExistingOut(absent)); err != nil {
		t.Fatalf("absent out: got %v", err)
	}

	denied := bucketState("new-strain.csv", "created-strain.csv")
	denied.Store = &stubObjectStore{statErr: errors.New("denied")}
	_, err := force(RejectExistingOut(denied))
	if err == nil || !strings.Contains(err.Error(), "denied") || errors.Is(err, errOutExists) {
		t.Fatalf("stat error: got %v want wrapped denied (not errOutExists)", err)
	}

	folder := baseState("in.csv", "out.csv")
	if _, err := force(RejectExistingOut(folder)); err != nil {
		t.Fatalf("folder mode without store: got %v", err)
	}

	noStore := bucketState("new-strain.csv", "created-strain.csv")
	if _, err := force(RejectExistingOut(noStore)); !errors.Is(err, errNoStore) {
		t.Fatalf("bucket mode without store: got %v want %v", err, errNoStore)
	}
}

func TestBucketPipelineStopsOnExistingOut(t *testing.T) {
	inKey := "dictybase/import/data/phenoannotation/2026-12-rdodson/new-strain.csv"
	outKey := "dictybase/export/data/phenoannotation/2026-12-rdodson/created-strain.csv"
	wantOut := []byte("already-created\n")
	store := &stubObjectStore{
		objects: map[string][]byte{
			inKey: []byte(
				strings.Join(recordHeader, ",") +
					"\n,wasA-,DDPHENO:0000151,,,,37010470," + testCuratorA + "\n",
			),
			outKey: slices.Clone(wantOut),
		},
	}
	st := bucketState("new-strain.csv", "created-strain.csv")
	st.Store = store

	_, err := force(F.Pipe5(
		st,
		IOE.Of[error, State],
		IOE.ChainEitherK(Valid),
		IOE.Chain(EnsureStore),
		IOE.Chain(RejectExistingOut),
		IOE.Bind(stateL.Rows.Set, ReadInput),
	))
	if !errors.Is(err, errOutExists) {
		t.Fatalf("pipeline on existing out: got %v want %v", err, errOutExists)
	}
	if len(store.putKeys) != 0 {
		t.Fatalf("expected 0 PutObject calls, got %v", store.putKeys)
	}
	if !slices.Equal(store.objects[outKey], wantOut) {
		t.Fatalf("existing output was modified: %q", string(store.objects[outKey]))
	}
}

func TestMinioObjectExists(t *testing.T) {
	var headStatus int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(
				w,
				`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`,
			)
			return
		}
		if headStatus == http.StatusOK {
			w.Header().Set("Content-Length", "0")
			w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
			w.Header().Set("ETag", `"abc"`)
		}
		w.WriteHeader(headStatus)
	}))
	t.Cleanup(srv.Close)

	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	check(t, err)
	st := bucketState("new-strain.csv", "created-strain.csv")
	st.Options.S3Server = host
	st.Options.S3ServerPort = port
	st, err = force(EnsureStore(st))
	check(t, err)

	key := outputKey(st)
	headStatus = http.StatusNotFound
	exists, err := st.Store.ObjectExists(context.Background(), st.Options.S3Bucket, key)
	if err != nil || exists {
		t.Fatalf("404 HEAD: got (%v, %v) want (false, nil)", exists, err)
	}

	headStatus = http.StatusOK
	exists, err = st.Store.ObjectExists(context.Background(), st.Options.S3Bucket, key)
	if err != nil || !exists {
		t.Fatalf("200 HEAD: got (%v, %v) want (true, nil)", exists, err)
	}

	headStatus = http.StatusForbidden
	exists, err = st.Store.ObjectExists(context.Background(), st.Options.S3Bucket, key)
	if err == nil || exists {
		t.Fatalf("403 HEAD: got (%v, %v) want (false, non-nil error)", exists, err)
	}
}

func TestReadInputValidation(t *testing.T) {
	dir := t.TempDir()
	hdr := strings.Join(recordHeader, ",")
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{"empty file", "", errNoHeader.Error()},
		{"wrong header", "a,b,c\n1,2,3\n", errBadHeader.Error()},
		{"no data rows", hdr + "\n", errEmptyInput.Error()},
		{"wrong column count", hdr + "\n,wasA-,DDPHENO:0000001\n", "wrong number of fields"},
		{
			"non-empty strain_id",
			hdr + "\nDBS0000001,wasA-,DDPHENO:0000001,,,,37010470," + testCuratorA + "\n",
			"row 2: strain_id must be empty",
		},
		{
			"blank descriptor",
			hdr + "\n,   ,DDPHENO:0000001,,,,37010470," + testCuratorA + "\n",
			"row 2: missing descriptor",
		},
		{
			"invalid pmid",
			hdr + "\n,wasA-,DDPHENO:0000001,,,,0," + testCuratorA + "\n",
			"row 2: invalid pmid",
		},
		{
			"invalid curator",
			hdr + "\n,wasA-,DDPHENO:0000001,,,,37010470,not-email\n",
			"row 2: invalid assigned_by",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".csv")
			check(t, os.WriteFile(path, []byte(tc.content), 0o600))
			_, err := force(ReadInput(baseState(path, filepath.Join(dir, "out.csv"))))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestBuildSpecsAndResolveRows(t *testing.T) {
	rows := []Record{
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorA},
		{Descriptor: "wasA-", PMID: "37010470", AssignedBy: testCuratorB},
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorA},
		{Descriptor: "cpnC-", PMID: "99999999", AssignedBy: testCuratorA},
	}
	st, err := E.UnwrapError(BuildSpecs(stateL.Rows.Set(rows)(baseState("in.csv", "out.csv"))))
	check(t, err)
	if len(st.Specs) != 2 ||
		st.Specs[0].Descriptor != "cpnC-" ||
		!slices.Equal(st.Specs[0].Publications, []string{"38378453", "99999999"}) ||
		st.Specs[1].Descriptor != "wasA-" {
		t.Fatalf("unexpected specs: %+v", st.Specs)
	}
	st.Created = []Created{
		{Descriptor: "cpnC-", StrainID: "DBS0000001"},
		{Descriptor: "wasA-", StrainID: "DBS0000002"},
	}
	st, err = E.UnwrapError(ResolveRows(st))
	check(t, err)
	want := []string{"DBS0000001", "DBS0000002", "DBS0000001", "DBS0000001"}
	for i, w := range want {
		if st.Resolved[i].StrainID != w {
			t.Fatalf("row %d: got %q want %q", i, st.Resolved[i].StrainID, w)
		}
	}

	conflict := []Record{
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorA},
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorB},
	}
	_, err = E.UnwrapError(BuildSpecs(stateL.Rows.Set(conflict)(baseState("in.csv", "out.csv"))))
	if err == nil || !strings.Contains(err.Error(), "conflicting assigned_by") {
		t.Fatalf("expected conflicting curator error, got %v", err)
	}
}

func TestNewStrainRequestAndValidation(t *testing.T) {
	opts := Options{
		Depositor:      testDepositor,
		Species:        testSpecies,
		StrainProperty: "REMI-seq",
	}
	spec := Spec{
		Descriptor:   "[act15]:GFP:trafE(1-19,44-445)",
		CreatedBy:    testCuratorA,
		Publications: []string{"37070811", "12345678"},
	}
	req := newStrainRequest(opts, spec)
	check(t, req.Validate())
	attrs := req.GetData().GetAttributes()
	if req.GetData().GetType() != strainResourceType ||
		attrs.GetCreatedBy() != testCuratorA ||
		attrs.GetUpdatedBy() != testCuratorA ||
		attrs.GetDepositor() != testDepositor ||
		attrs.GetLabel() != spec.Descriptor ||
		attrs.GetSpecies() != testSpecies ||
		!slices.Equal(attrs.GetPublications(), spec.Publications) ||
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
		st := baseState("in.csv", "out.csv")
		st.Client = &stubStockClient{
			handler: func(_ context.Context, _ *pb.NewStrain, _ int) (*pb.Strain, error) {
				return resp, nil
			},
		}
		st.Specs = []Spec{
			{Descriptor: "wasA-", CreatedBy: testCuratorA, Publications: []string{"1"}},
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
	st := baseState("in.csv", "out.csv")
	st.Context = ctx
	st.Client = client
	st.Specs = []Spec{
		{Descriptor: "first-", CreatedBy: testCuratorA, Publications: []string{"1"}},
		{Descriptor: "second-", CreatedBy: testCuratorA, Publications: []string{"2"}},
	}
	if _, err := force(CreateStrains(st)); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v want context.Canceled", err)
	}
	if len(client.requests) != 1 {
		t.Fatalf("expected stop after 1 RPC on cancel, got %d", len(client.requests))
	}
}

func TestCreateWithDialClosesConn(t *testing.T) {
	tracker := newConnCloseTracker()
	srv := &fakeStockServer{}
	host, port := startFakeGRPCServer(t, srv, grpc.StatsHandler(tracker))

	st := baseState("in.csv", "out.csv")
	st.Options.StockHost = host
	st.Options.StockPort = port
	st.Specs = []Spec{
		{Descriptor: "wasA-", CreatedBy: testCuratorA, Publications: []string{"37010470"}},
	}
	created, err := force(CreateWithDial(st))
	check(t, err)
	if len(created) != 1 || created[0].StrainID != "DBS0000001" {
		t.Fatalf("unexpected created: %+v", created)
	}
	select {
	case <-tracker.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("gRPC connection was not closed after CreateWithDial")
	}
}

func TestProcess(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	srv := &fakeStockServer{}
	host, port := startFakeGRPCServer(t, srv)

	inPath := filepath.Join(dir, "new-strain.csv")
	outPath := filepath.Join(dir, "out", "created-strain.csv")
	writeProcessFixture(t, inPath)
	orig, err := os.ReadFile(inPath)
	check(t, err)

	msg := invokeEnv(
		t,
		[]string{"STOCK_API_SERVICE_HOST=" + host, "STOCK_API_SERVICE_PORT=" + port},
		bin,
		0,
		"create-strains",
		"--input", inPath,
		"--out", outPath,
	)
	requireLines(
		t,
		msg,
		`created strain_id=DBS0000001 descriptor="cpnC-"`,
		`created strain_id=DBS0000002 descriptor="[act15]:GFP:trafE(1-19,44-445)"`,
	)
	if !strings.Contains(msg, "rows=3 created=2 out="+outPath) {
		t.Fatalf("unexpected summary: %q", msg)
	}
	after, err := os.ReadFile(inPath)
	check(t, err)
	if !slices.Equal(orig, after) {
		t.Fatal("input CSV was modified")
	}
	got := readCSV(t, outPath)
	if len(got) != 4 || !slices.Equal(got[0], recordHeader) ||
		got[1][0] != "DBS0000001" || got[2][0] != "DBS0000002" || got[3][0] != "DBS0000001" {
		t.Fatalf("unexpected resolved CSV: %v", got)
	}
	if len(srv.requests) != 2 {
		t.Fatalf("expected 2 CreateStrain RPCs, got %d", len(srv.requests))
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
	failOut := filepath.Join(dir, "fail-out.csv")
	failMsg := invokeEnv(
		t,
		nil,
		bin,
		1,
		"create-strains",
		"--input", inPath,
		"--out", failOut,
		"--stock-grpc-host", fHost,
		"--stock-grpc-port", fPort,
	)
	if _, statErr := os.Stat(failOut); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("output must not be written on RPC failure: %v", statErr)
	}
	requireLines(t, failMsg, `created strain_id=DBS0000001 descriptor="cpnC-"`)
}

func requireLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out, line) {
			t.Fatalf("missing log line %q in %q", line, out)
		}
	}
}

func TestReadInputRejectsAliasedOutput(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	in := filepath.Join(dir, "new-strain.csv")
	writeCSVFixture(t, in, [][]string{
		recordHeader,
		{"", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCuratorA},
	})
	symlink := filepath.Join(dir, "link.csv")
	check(t, os.Symlink(in, symlink))
	hardlink := filepath.Join(dir, "hard.csv")
	check(t, os.Link(in, hardlink))
	cases := []struct {
		name string
		out  string
	}{
		{"relative alias of absolute input", "new-strain.csv"},
		{"symlink to input", symlink},
		{"hard link to input", hardlink},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := baseState(in, tc.out)
			_, err := E.UnwrapError(Valid(st))
			check(t, err)
			if _, err := force(ReadInput(st)); !errors.Is(err, errSamePath) {
				t.Fatalf("got %v want %v", err, errSamePath)
			}
		})
	}
	outDir := filepath.Join(dir, "outdir")
	check(t, os.Mkdir(outDir, 0o755))
	if _, err := force(ReadInput(baseState(in, outDir))); !errors.Is(err, errOutIsDir) {
		t.Fatalf("directory out: got %v want %v", err, errOutIsDir)
	}
	other := filepath.Join(dir, "other.csv")
	check(t, os.WriteFile(other, []byte("x"), 0o600))
	for _, out := range []string{other, filepath.Join(dir, "missing.csv")} {
		if _, err := force(ReadInput(baseState(in, out))); err != nil {
			t.Fatalf("out %s: unexpected error %v", out, err)
		}
	}
}

func TestProcessRejectsBeforeRPC(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	srv := &fakeStockServer{}
	host, port := startFakeGRPCServer(t, srv)
	env := []string{"STOCK_API_SERVICE_HOST=" + host, "STOCK_API_SERVICE_PORT=" + port}

	good := filepath.Join(dir, "good.csv")
	writeCSVFixture(t, good, [][]string{
		recordHeader,
		{"", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCuratorA},
	})
	link := filepath.Join(dir, "link.csv")
	check(t, os.Symlink(good, link))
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
		name, in, out, want string
	}{
		{"malformed row", malformed, filepath.Join(dir, "o1.csv"), "invalid pmid"},
		{"conflicting curators", conflict, filepath.Join(dir, "o2.csv"), "conflicting assigned_by"},
		{"symlinked out", good, link, errSamePath.Error()},
		{"directory out", good, dir, errOutIsDir.Error()},
	}
	for _, tc := range cases {
		msg := invokeEnv(t, env, bin, 1, "create-strains", "--input", tc.in, "--out", tc.out)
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

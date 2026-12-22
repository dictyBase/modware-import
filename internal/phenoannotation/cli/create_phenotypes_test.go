package cli

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	cli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const phenoCurator = "robert-dodson@northwestern.edu"

// fakePhenotypeServer serves GetStrain and CreatePhenotype and records the
// sequence of the calls.
type fakePhenotypeServer struct {
	mu             sync.Mutex
	known          map[string]bool
	calls          []string
	failAnnotation bool
}

// phenoStockServer and phenoAnnoServer expose one fakePhenotypeServer as the
// stock and the annotation services.
type phenoStockServer struct {
	pb.UnimplementedStockServiceServer
	*fakePhenotypeServer
}

type phenoAnnoServer struct {
	anno.UnimplementedTaggedAnnotationServiceServer
	*fakePhenotypeServer
}

func (s phenoStockServer) GetStrain(_ context.Context, req *pb.StockId) (*pb.Strain, error) {
	return s.getStrain(req)
}

func (s phenoAnnoServer) CreatePhenotype(
	_ context.Context,
	req *anno.NewPhenotype,
) (*anno.TaggedAnnotationGroup, error) {
	return s.createPhenotype(req)
}

func (s *fakePhenotypeServer) getStrain(req *pb.StockId) (*pb.Strain, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, "GetStrain "+req.GetId())
	if !s.known[req.GetId()] {
		return nil, status.Error(codes.NotFound, "strain not found")
	}
	return &pb.Strain{Data: &pb.Strain_Data{Type: "strain", Id: req.GetId()}}, nil
}

func (s *fakePhenotypeServer) createPhenotype(
	req *anno.NewPhenotype,
) (*anno.TaggedAnnotationGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	attrs := req.GetData().GetAttributes()
	s.calls = append(s.calls, "CreatePhenotype "+attrs.GetEntryId()+" "+attrs.GetPhenotype())
	if s.failAnnotation {
		return nil, status.Error(codes.Internal, "annotation failed")
	}
	return &anno.TaggedAnnotationGroup{GroupId: "grp"}, nil
}

func (s *fakePhenotypeServer) callLog() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.calls, "; ")
}

func (s *fakePhenotypeServer) createCount() int {
	return strings.Count(s.callLog(), "CreatePhenotype")
}

func startFakePhenotypeServer(
	t *testing.T,
	srv *fakePhenotypeServer,
	opts ...grpc.ServerOption,
) (string, string) {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer(opts...)
	pb.RegisterStockServiceServer(gs, phenoStockServer{fakePhenotypeServer: srv})
	anno.RegisterTaggedAnnotationServiceServer(gs, phenoAnnoServer{fakePhenotypeServer: srv})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gs.Serve(lis)
	}()
	t.Cleanup(func() {
		gs.GracefulStop()
		<-done
	})
	host, port, err := net.SplitHostPort(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return host, port
}

func knownStrains() *fakePhenotypeServer {
	return &fakePhenotypeServer{known: map[string]bool{"DBS0000001": true, "DBS0000002": true}}
}

var phenotypeHeader = []string{
	"strain_id", "descriptor", "pheno_id", "assay_id", "env_id", "note", "pmid", "assigned_by",
}

func writePhenotypeCSV(t *testing.T, path string, rows ...[]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := csv.NewWriter(f).WriteAll(append([][]string{phenotypeHeader}, rows...)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func goodPhenotypeRows() [][]string {
	return [][]string{
		{"DBS0000002", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", phenoCurator},
		{
			"DBS0000001",
			"axeA2",
			"DDPHENO:0001068",
			"DDASSAY:0000007",
			"",
			"n",
			"38378453",
			phenoCurator,
		},
		{
			"DBS0000002",
			"wasA-",
			"DDPHENO:0000149",
			"",
			"DDENVIR:0000002",
			"",
			"37010470",
			phenoCurator,
		},
	}
}

func newCreatePhenotypesTestCommand() *cli.Command {
	return &cli.Command{
		Name:   "create-phenotypes",
		Before: BeforeCreatePhenotypes,
		Action: RunCreatePhenotypes,
		After:  AfterCreatePhenotypes,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "log-file"},
			&cli.StringFlag{Name: "log-file-bucket-path", Value: "import/log/phenoannotation"},
			&cli.StringFlag{Name: "log-level", Value: "info"},
			&cli.StringFlag{Name: "log-format", Value: "json"},
			&cli.StringFlag{Name: "input"},
			&cli.StringFlag{Name: "input-source", Value: "folder"},
			&cli.StringFlag{Name: "s3-bucket", Value: "dictybase"},
			&cli.StringFlag{Name: "s3-bucket-path", Value: "import/data/phenoannotation"},
			&cli.StringFlag{Name: "batch"},
			&cli.StringFlag{Name: "s3-server", Value: "minio"},
			&cli.StringFlag{Name: "s3-server-port"},
			&cli.StringFlag{Name: "access-key"},
			&cli.StringFlag{Name: "secret-key"},
			&cli.StringFlag{Name: "annotation-grpc-host", Required: true},
			&cli.StringFlag{Name: "annotation-grpc-port", Required: true},
			&cli.StringFlag{Name: "stock-grpc-host", Required: true},
			&cli.StringFlag{Name: "stock-grpc-port", Required: true},
		},
	}
}

func phenotypeArgs(in, host, port string, extra ...string) []string {
	args := []string{
		"create-phenotypes",
		"--input", in,
		"--stock-grpc-host", host,
		"--stock-grpc-port", port,
		"--annotation-grpc-host", host,
		"--annotation-grpc-port", port,
	}
	return append(args, extra...)
}

func TestCreatePhenotypesChecksStrainsThenCreates(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "phenotype.csv")
	writePhenotypeCSV(t, in, goodPhenotypeRows()...)
	logPath := filepath.Join(dir, "run.log")
	srv := knownStrains()
	host, port := startFakePhenotypeServer(t, srv)

	before := openFDs(t)
	err := newCreatePhenotypesTestCommand().Run(
		context.Background(),
		phenotypeArgs(in, host, port, "--log-file", logPath),
	)
	if err != nil {
		t.Fatal(err)
	}
	want := "GetStrain DBS0000002; GetStrain DBS0000001; " +
		"CreatePhenotype DBS0000002 DDPHENO_0000151; " +
		"CreatePhenotype DBS0000001 DDPHENO_0001068; " +
		"CreatePhenotype DBS0000002 DDPHENO_0000149"
	if got := srv.callLog(); got != want {
		t.Fatalf("calls:\n got %s\nwant %s", got, want)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	summary := `"msg":"create-phenotypes summary","total_phenotypes":3,"created_phenotypes":3`
	if !strings.Contains(string(data), summary) ||
		strings.Count(string(data), `"msg":"created phenotype"`) != 3 {
		t.Fatalf("unexpected log file: %s", data)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != logFileMode {
		t.Fatalf("log file mode = %v, want %v", info.Mode().Perm(), logFileMode)
	}
	waitForFDs(t, before)
}

func TestCreatePhenotypesClosesBothConns(t *testing.T) {
	for _, tc := range []struct {
		name    string
		srv     *fakePhenotypeServer
		wantErr bool
		// annoUsed is false when the run stops before the first annotation
		// RPC. gRPC dials lazily, so that connection never opens.
		annoUsed bool
	}{
		{"success", knownStrains(), false, true},
		{"annotation error", &fakePhenotypeServer{
			known: knownStrains().known, failAnnotation: true,
		}, true, true},
		{"missing strain", new(fakePhenotypeServer), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			in := filepath.Join(dir, "phenotype.csv")
			writePhenotypeCSV(t, in, goodPhenotypeRows()...)
			stockTracker := newConnCloseTracker()
			annoTracker := newConnCloseTracker()
			stockHost, stockPort := startFakePhenotypeServer(
				t,
				tc.srv,
				grpc.StatsHandler(stockTracker),
			)
			annoHost, annoPort := startFakePhenotypeServer(
				t,
				tc.srv,
				grpc.StatsHandler(annoTracker),
			)

			err := newCreatePhenotypesTestCommand().Run(context.Background(), []string{
				"create-phenotypes",
				"--input", in,
				"--stock-grpc-host", stockHost,
				"--stock-grpc-port", stockPort,
				"--annotation-grpc-host", annoHost,
				"--annotation-grpc-port", annoPort,
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("got error %v, want error %v", err, tc.wantErr)
			}
			requireConnClosed(t, "stock", stockTracker.closed)
			if tc.annoUsed {
				requireConnClosed(t, "annotation", annoTracker.closed)
			}
		})
	}
}

func TestCreatePhenotypesMissingStrainsFailBeforeCreate(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "phenotype.csv")
	writePhenotypeCSV(t, in, append(
		goodPhenotypeRows(),
		[]string{"DBS0000009", "x", "DDPHENO:0000151", "", "", "", "1", phenoCurator},
		[]string{"DBS0000008", "y", "DDPHENO:0000151", "", "", "", "1", phenoCurator},
	)...)
	srv := knownStrains()
	host, port := startFakePhenotypeServer(t, srv)

	err := newCreatePhenotypesTestCommand().Run(context.Background(), phenotypeArgs(in, host, port))
	if err == nil || !strings.Contains(err.Error(), "strains not found: DBS0000009, DBS0000008") {
		t.Fatalf("expected missing strains error, got %v", err)
	}
	if n := srv.createCount(); n != 0 {
		t.Fatalf("CreatePhenotype called %d time(s)", n)
	}
}

func TestCreatePhenotypesInvalidInputFailsBeforeRequests(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		rows [][]string
		want string
	}{
		{"invalid rows", [][]string{
			goodPhenotypeRows()[0],
			{"DBS1", "a", "DDPHENO:0000151", "", "", "", "1", phenoCurator},
			{"DBS0000001", "a", "DDPHENO:0000151", "", "", "", "1", "not-email"},
		}, "2 invalid row(s)"},
		{"no data rows", nil, "input CSV has no data rows"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".csv")
			writePhenotypeCSV(t, in, tc.rows...)
			srv := knownStrains()
			host, port := startFakePhenotypeServer(t, srv)

			err := newCreatePhenotypesTestCommand().Run(context.Background(), phenotypeArgs(in, host, port))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want substring %q", err, tc.want)
			}
			if calls := srv.callLog(); calls != "" {
				t.Fatalf("unexpected RPCs: %s", calls)
			}
		})
	}
}

func TestCreatePhenotypesCancelledRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "phenotype.csv")
	writePhenotypeCSV(t, in, goodPhenotypeRows()...)
	srv := knownStrains()
	host, port := startFakePhenotypeServer(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := newCreatePhenotypesTestCommand().Run(ctx, phenotypeArgs(in, host, port))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if calls := srv.callLog(); calls != "" {
		t.Fatalf("unexpected RPCs: %s", calls)
	}
}

func TestCreatePhenotypesMissingRequiredFlagSkipsDial(t *testing.T) {
	err := newCreatePhenotypesTestCommand().Run(context.Background(), []string{
		"create-phenotypes",
		"--stock-grpc-port", "9560",
		"--annotation-grpc-host", "localhost",
		"--annotation-grpc-port", "9561",
	})
	if err == nil || !strings.Contains(err.Error(), "stock-grpc-host") {
		t.Fatalf("expected missing stock-grpc-host error, got %v", err)
	}
}

func TestRunCreatePhenotypesRequiresContextResources(t *testing.T) {
	err := RunCreatePhenotypes(context.Background(), newCreatePhenotypesTestCommand())
	if !errors.Is(err, errMissingPhenotypeResources) {
		t.Fatalf("got %v, want %v", err, errMissingPhenotypeResources)
	}
}

func TestCreatePhenotypesFailedOpenClosesEarlierResources(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "phenotype.csv")
	writePhenotypeCSV(t, in, goodPhenotypeRows()...)
	srv := knownStrains()
	host, port := startFakePhenotypeServer(t, srv)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"bad annotation host", []string{
			"create-phenotypes",
			"--input", in,
			"--log-file", filepath.Join(dir, "run.log"),
			"--stock-grpc-host", host,
			"--stock-grpc-port", port,
			"--annotation-grpc-host", "%zz",
			"--annotation-grpc-port", "9561",
		}, "annotation gRPC"},
		{"missing input", phenotypeArgs(
			filepath.Join(dir, "missing.csv"), host, port,
			"--log-file", filepath.Join(dir, "run.log"),
		), "no such file"},
		{"bucket flags", phenotypeArgs(
			"phenotype.csv", host, port,
			"--input-source", "bucket",
			"--batch", "b1",
			"--log-file", filepath.Join(dir, "run.log"),
		), "--access-key"},
		{"bucket store dial", phenotypeBucketArgs(
			host, port, "%zz", "9000",
			"--log-file", filepath.Join(dir, "run.log"),
		), "connect S3/MinIO"},
		{"bucket object open", phenotypeBucketArgs(
			host, port, "127.0.0.1", "9000",
			"--s3-bucket", "ab",
			"--log-file", filepath.Join(dir, "run.log"),
		), "Bucket name"},
		{"log file alias", aliasArgs(t, in, host, port), "must differ"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := openFDs(t)
			err := newCreatePhenotypesTestCommand().Run(context.Background(), tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want substring %q", err, tc.want)
			}
			if after := openFDs(t); after != before {
				t.Fatalf("open file descriptors changed from %d to %d", before, after)
			}
			if calls := srv.callLog(); calls != "" {
				t.Fatalf("unexpected RPCs: %s", calls)
			}
		})
	}
}

func aliasArgs(t *testing.T, in, host, port string) []string {
	t.Helper()
	alias := filepath.Join(filepath.Dir(in), "alias.log")
	if err := os.Link(in, alias); err != nil {
		t.Fatal(err)
	}
	return phenotypeArgs(in, host, port, "--log-file", alias)
}

// phenotypeBucketArgs builds the arguments of a bucket-mode run with all the
// bucket flags.
func phenotypeBucketArgs(grpcHost, grpcPort, s3Host, s3Port string, extra ...string) []string {
	return append(phenotypeArgs(
		"phenotype.csv", grpcHost, grpcPort,
		"--input-source", "bucket",
		"--batch", "b1",
		"--s3-bucket-path", "import",
		"--s3-server", s3Host,
		"--s3-server-port", s3Port,
		"--access-key", "k",
		"--secret-key", "s",
	), extra...)
}

// fakeS3 answers bucket-location lookups, serves objects from memory, and
// keeps uploads. It records the path of each object read.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	paths   []string
	uploads map[string]string
	failPut bool
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("location") {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(
			w,
			`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`,
		)
		return
	}
	if r.Method == http.MethodPut {
		f.putObject(w, r)
		return
	}
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	data, ok := f.objects[r.URL.Path]
	f.mu.Unlock()
	if !ok {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
		return
	}
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
	w.Header().Set("ETag", `"abc"`)
	_, _ = w.Write(data)
}

func (f *fakeS3) putObject(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failPut {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	f.uploads[r.URL.Path] = string(body)
	w.Header().Set("ETag", `"abc"`)
}

func (f *fakeS3) requested() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.paths)
}

func startObjectS3(t *testing.T, objects map[string][]byte) (string, string, *fakeS3) {
	t.Helper()
	s3 := &fakeS3{objects: objects, uploads: map[string]string{}}
	srv := httptest.NewUnstartedServer(s3)
	// Without keep-alive, idle HTTP connections stay out of the open
	// descriptor count after a run.
	srv.Config.SetKeepAlivesEnabled(false)
	srv.Start()
	t.Cleanup(srv.Close)
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return host, port, s3
}

func phenotypeCSVBytes(t *testing.T, rows ...[]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := csv.NewWriter(&buf).
		WriteAll(append([][]string{phenotypeHeader}, rows...)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCreatePhenotypesBucketModeRunsLikeFolderMode(t *testing.T) {
	const objectPath = "/dictybase/import/b1/phenotype.csv"
	s3Host, s3Port, s3 := startObjectS3(t, map[string][]byte{
		objectPath: phenotypeCSVBytes(t, goodPhenotypeRows()...),
	})
	srv := knownStrains()
	host, port := startFakePhenotypeServer(t, srv)
	logPath := filepath.Join(t.TempDir(), "run.log")

	before := openFDs(t)
	err := newCreatePhenotypesTestCommand().Run(
		context.Background(),
		phenotypeBucketArgs(host, port, s3Host, s3Port, "--log-file", logPath),
	)
	if err != nil {
		t.Fatal(err)
	}
	want := "GetStrain DBS0000002; GetStrain DBS0000001; " +
		"CreatePhenotype DBS0000002 DDPHENO_0000151; " +
		"CreatePhenotype DBS0000001 DDPHENO_0001068; " +
		"CreatePhenotype DBS0000002 DDPHENO_0000149"
	if got := srv.callLog(); got != want {
		t.Fatalf("calls:\n got %s\nwant %s", got, want)
	}
	if got := s3.requested(); !slices.Equal(got, []string{objectPath}) {
		t.Fatalf("S3 object requests = %v, want [%s]", got, objectPath)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	summary := `"msg":"create-phenotypes summary","total_phenotypes":3,"created_phenotypes":3`
	if !strings.Contains(string(data), summary) {
		t.Fatalf("unexpected log file: %s", data)
	}
	waitForFDs(t, before)
}

func TestCreatePhenotypesBucketInvalidRowsFailBeforeRequests(t *testing.T) {
	s3Host, s3Port, _ := startObjectS3(t, map[string][]byte{
		"/dictybase/import/b1/phenotype.csv": phenotypeCSVBytes(t,
			[]string{"DBS1", "a", "DDPHENO:0000151", "", "", "", "1", phenoCurator},
		),
	})
	srv := knownStrains()
	host, port := startFakePhenotypeServer(t, srv)

	err := newCreatePhenotypesTestCommand().Run(
		context.Background(),
		phenotypeBucketArgs(host, port, s3Host, s3Port),
	)
	if err == nil || !strings.Contains(err.Error(), "1 invalid row(s)") {
		t.Fatalf("got %v, want 1 invalid row(s)", err)
	}
	if calls := srv.callLog(); calls != "" {
		t.Fatalf("unexpected RPCs: %s", calls)
	}
}

func TestCreatePhenotypesBucketInvalidFlagsSkipMinio(t *testing.T) {
	srv := knownStrains()
	host, port := startFakePhenotypeServer(t, srv)
	s3Host, s3Port, s3 := startFakeS3(t)
	cases := []struct {
		name  string
		extra []string
		want  string
	}{
		{"missing port", []string{"--s3-server-port", ""}, "--s3-server-port"},
		{"missing access key", []string{"--access-key", ""}, "--access-key"},
		{"missing secret key", []string{"--secret-key", ""}, "--secret-key"},
		{"missing batch", []string{"--batch", ""}, "--batch is required"},
		{"input with dir", []string{"--input", "pheno_normalize/phenotype.csv"}, "bare file name"},
		{"input with dot dir", []string{"--input", "./phenotype.csv"}, "bare file name"},
		{"dotdot input", []string{"--input", ".."}, "bare file name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := newCreatePhenotypesTestCommand().Run(
				context.Background(),
				phenotypeBucketArgs(host, port, s3Host, s3Port, tc.extra...),
			)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want substring %q", err, tc.want)
			}
		})
	}
	if n := s3.accepted(); n != 0 {
		t.Fatalf("connected to MinIO %d time(s)", n)
	}
	if calls := srv.callLog(); calls != "" {
		t.Fatalf("unexpected RPCs: %s", calls)
	}
	// Control: with valid bucket flags, the run reaches the fake S3 server, so
	// the zero count above is not an artifact of a lazy client.
	ctlErr := newCreatePhenotypesTestCommand().Run(
		context.Background(),
		phenotypeBucketArgs(host, port, s3Host, s3Port),
	)
	if s3.accepted() == 0 {
		t.Fatalf("control run did not reach the fake S3 server: %v", ctlErr)
	}
}

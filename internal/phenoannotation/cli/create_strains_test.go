package cli

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	cli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
)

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

type fakeCreateStrainsServer struct {
	pb.UnimplementedStockServiceServer
	mu             sync.Mutex
	strains        int
	annotations    int
	failAnnotation bool
}

func (s *fakeCreateStrainsServer) CreateStrain(
	_ context.Context,
	_ *pb.NewStrain,
) (*pb.Strain, error) {
	s.mu.Lock()
	s.strains++
	n := s.strains
	s.mu.Unlock()
	return &pb.Strain{Data: &pb.Strain_Data{Id: fmt.Sprintf("DBS%07d", n)}}, nil
}

type fakeAnnoServer struct {
	anno.UnimplementedTaggedAnnotationServiceServer
	stock *fakeCreateStrainsServer
}

func (a *fakeAnnoServer) CreatePhenotype(
	_ context.Context,
	_ *anno.NewPhenotype,
) (*anno.TaggedAnnotationGroup, error) {
	s := a.stock
	s.mu.Lock()
	s.annotations++
	fail := s.failAnnotation
	s.mu.Unlock()
	if fail {
		return nil, status.Error(codes.Internal, "annotation failed")
	}
	return new(anno.TaggedAnnotationGroup), nil
}

func startFakeGRPCServer(
	t *testing.T,
	srv *fakeCreateStrainsServer,
	opts ...grpc.ServerOption,
) (string, string) {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer(opts...)
	pb.RegisterStockServiceServer(gs, srv)
	anno.RegisterTaggedAnnotationServiceServer(gs, &fakeAnnoServer{stock: srv})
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

func requireConnClosed(t *testing.T, label string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s gRPC connection was not closed", label)
	}
}

func writeStrainCSV(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	rows := [][]string{
		{
			"strain_id",
			"descriptor",
			"pheno_id",
			"assay_id",
			"env_id",
			"note",
			"pmid",
			"assigned_by",
		},
		{"", "wasA-", "DDPHENO:0000001", "", "", "", "37010470", "robert-dodson@northwestern.edu"},
	}
	if err := csv.NewWriter(f).WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func newCreateStrainsTestCommand() *cli.Command {
	return &cli.Command{
		Name:   "create-strains",
		Before: BeforeCreateStrains,
		Action: RunCreateStrains,
		After:  AfterCreateStrains,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "log-file"},
			&cli.StringFlag{Name: "log-file-bucket-path", Value: "import/log/phenoannotation"},
			&cli.StringFlag{Name: "log-level", Value: "info"},
			&cli.StringFlag{Name: "log-format", Value: "json"},
			&cli.StringFlag{Name: "input"},
			&cli.StringFlag{Name: "input-source", Value: "folder"},
			&cli.StringFlag{Name: "s3-bucket"},
			&cli.StringFlag{Name: "s3-bucket-path"},
			&cli.StringFlag{Name: "batch"},
			&cli.StringFlag{Name: "s3-server"},
			&cli.StringFlag{Name: "s3-server-port"},
			&cli.StringFlag{Name: "access-key"},
			&cli.StringFlag{Name: "secret-key"},
			&cli.StringFlag{Name: "annotation-grpc-host", Required: true},
			&cli.StringFlag{Name: "annotation-grpc-port", Required: true},
			&cli.StringFlag{Name: "stock-grpc-host", Required: true},
			&cli.StringFlag{Name: "stock-grpc-port", Required: true},
			&cli.StringFlag{Name: "depositor", Value: "dictystocks@northwestern.edu"},
			&cli.StringFlag{Name: "species", Value: "Dictyostelium discoideum"},
			&cli.StringFlag{Name: "strain-property"},
		},
	}
}

func TestCreateStrainsCancelledRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	out := filepath.Join(dir, "created-strain.csv")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(ctx, []string{
		"create-strains",
		"--input", in,
		"--stock-grpc-host", "127.0.0.1",
		"--stock-grpc-port", "9560",
		"--annotation-grpc-host", "localhost",
		"--annotation-grpc-port", "9561",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(out); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal(statErr)
	}
}

func TestCreateStrainsClosesBothConns(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	writeStrainCSV(t, in)

	stockTracker := newConnCloseTracker()
	annoTracker := newConnCloseTracker()
	srv := &fakeCreateStrainsServer{}
	stockHost, stockPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(stockTracker))
	annoHost, annoPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(annoTracker))

	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--input", in,
		"--stock-grpc-host", stockHost,
		"--stock-grpc-port", stockPort,
		"--annotation-grpc-host", annoHost,
		"--annotation-grpc-port", annoPort,
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.strains != 1 || srv.annotations != 1 {
		t.Fatalf("unexpected RPC counts: strains=%d annotations=%d", srv.strains, srv.annotations)
	}
	requireConnClosed(t, "stock", stockTracker.closed)
	requireConnClosed(t, "annotation", annoTracker.closed)
}

func TestCreateStrainsClosesBothConnsOnError(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	writeStrainCSV(t, in)

	stockTracker := newConnCloseTracker()
	annoTracker := newConnCloseTracker()
	srv := &fakeCreateStrainsServer{failAnnotation: true}
	stockHost, stockPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(stockTracker))
	annoHost, annoPort := startFakeGRPCServer(t, srv, grpc.StatsHandler(annoTracker))

	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--input", in,
		"--stock-grpc-host", stockHost,
		"--stock-grpc-port", stockPort,
		"--annotation-grpc-host", annoHost,
		"--annotation-grpc-port", annoPort,
	})
	if err == nil {
		t.Fatal("expected error from create-strains")
	}
	requireConnClosed(t, "stock", stockTracker.closed)
	requireConnClosed(t, "annotation", annoTracker.closed)
}

func TestCreateStrainsMissingRequiredFlagSkipsDial(t *testing.T) {
	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--stock-grpc-port", "9560",
		"--annotation-grpc-host", "localhost",
		"--annotation-grpc-port", "9561",
	})
	if err == nil || !strings.Contains(err.Error(), "stock-grpc-host") {
		t.Fatalf("expected missing stock-grpc-host error, got %v", err)
	}
}

func TestRunCreateStrainsRequiresContextResources(t *testing.T) {
	cmd := newCreateStrainsTestCommand()
	err := RunCreateStrains(context.Background(), cmd)
	if !errors.Is(err, errMissingResources) {
		t.Fatalf("got %v, want %v", err, errMissingResources)
	}
}

const maxProbeFD = 4096

// openFDs counts the open file descriptors of the test process.
func openFDs(t *testing.T) int {
	t.Helper()
	var st syscall.Stat_t
	count := 0
	for fd := range maxProbeFD {
		if syscall.Fstat(fd, &st) == nil {
			count++
		}
	}
	return count
}

func TestCreateStrainsFailedOpenClosesEarlierResources(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	writeStrainCSV(t, in)
	srv := &fakeCreateStrainsServer{}
	stockHost, stockPort := startFakeGRPCServer(t, srv)

	before := openFDs(t)
	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--input", in,
		"--log-file", filepath.Join(dir, "run.log"),
		"--stock-grpc-host", stockHost,
		"--stock-grpc-port", stockPort,
		"--annotation-grpc-host", "%zz",
		"--annotation-grpc-port", "9561",
	})
	if err == nil || !strings.Contains(err.Error(), "annotation gRPC") {
		t.Fatalf("expected annotation dial error, got %v", err)
	}
	if after := openFDs(t); after != before {
		t.Fatalf("open file descriptors changed from %d to %d", before, after)
	}
	if srv.strains != 0 || srv.annotations != 0 {
		t.Fatalf("unexpected RPC counts: strains=%d annotations=%d", srv.strains, srv.annotations)
	}
}

func TestCreateStrainsLogFileAliasFailsBeforeRequests(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	writeStrainCSV(t, in)
	alias := filepath.Join(dir, "alias.log")
	if err := os.Link(in, alias); err != nil {
		t.Fatal(err)
	}
	srv := &fakeCreateStrainsServer{}
	host, port := startFakeGRPCServer(t, srv)

	before := openFDs(t)
	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--input", in,
		"--log-file", alias,
		"--stock-grpc-host", host,
		"--stock-grpc-port", port,
		"--annotation-grpc-host", host,
		"--annotation-grpc-port", port,
	})
	if err == nil || !strings.Contains(err.Error(), "must differ") {
		t.Fatalf("expected log file alias error, got %v", err)
	}
	if after := openFDs(t); after != before {
		t.Fatalf("open file descriptors changed from %d to %d", before, after)
	}
	if srv.strains != 0 || srv.annotations != 0 {
		t.Fatalf("unexpected RPC counts: strains=%d annotations=%d", srv.strains, srv.annotations)
	}
}

func TestCreateStrainsMissingInputFailsBeforeRequests(t *testing.T) {
	dir := t.TempDir()
	srv := &fakeCreateStrainsServer{}
	host, port := startFakeGRPCServer(t, srv)

	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--input", filepath.Join(dir, "missing.csv"),
		"--stock-grpc-host", host,
		"--stock-grpc-port", port,
		"--annotation-grpc-host", host,
		"--annotation-grpc-port", port,
	})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing input error, got %v", err)
	}
	if srv.strains != 0 || srv.annotations != 0 {
		t.Fatalf("unexpected RPC counts: strains=%d annotations=%d", srv.strains, srv.annotations)
	}
}

// The input passes the log file check (os.Stat) but cannot be opened, so the
// stream open fails after the log file and the connections are open.
func TestCreateStrainsFailedStreamOpenClosesLogFile(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	writeStrainCSV(t, in)
	if err := os.Chmod(in, 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(in); err == nil {
		_ = f.Close()
		t.Skip("the test user can read a file with mode 0")
	}
	srv := &fakeCreateStrainsServer{}
	host, port := startFakeGRPCServer(t, srv)

	before := openFDs(t)
	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--input", in,
		"--log-file", filepath.Join(dir, "run.log"),
		"--stock-grpc-host", host,
		"--stock-grpc-port", port,
		"--annotation-grpc-host", host,
		"--annotation-grpc-port", port,
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected permission error, got %v", err)
	}
	if after := openFDs(t); after != before {
		t.Fatalf("open file descriptors changed from %d to %d", before, after)
	}
	if srv.strains != 0 || srv.annotations != 0 {
		t.Fatalf("unexpected RPC counts: strains=%d annotations=%d", srv.strains, srv.annotations)
	}
}

// acceptCounter counts the TCP connections that a fake S3 server accepts.
type acceptCounter struct {
	mu    sync.Mutex
	count int
}

func (a *acceptCounter) accepted() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count
}

func startFakeS3(t *testing.T) (string, string, *acceptCounter) {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	counter := new(acceptCounter)
	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			counter.mu.Lock()
			counter.count++
			counter.mu.Unlock()
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = lis.Close() })
	host, port, err := net.SplitHostPort(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return host, port, counter
}

func bucketArgs(grpcHost, grpcPort, s3Host, s3Port string, extra ...string) []string {
	args := []string{
		"create-strains",
		"--input", "new-strain.csv",
		"--input-source", "bucket",
		"--batch", "b1",
		"--s3-bucket", "dictybase",
		"--s3-bucket-path", "import",
		"--s3-server", s3Host,
		"--s3-server-port", s3Port,
		"--stock-grpc-host", grpcHost,
		"--stock-grpc-port", grpcPort,
		"--annotation-grpc-host", grpcHost,
		"--annotation-grpc-port", grpcPort,
	}
	return append(args, extra...)
}

func TestCreateStrainsBucketMissingFlagsSkipsMinio(t *testing.T) {
	srv := &fakeCreateStrainsServer{}
	host, port := startFakeGRPCServer(t, srv)
	s3Host, s3Port, s3 := startFakeS3(t)

	err := newCreateStrainsTestCommand().Run(
		context.Background(),
		bucketArgs(host, port, s3Host, s3Port),
	)
	if err == nil || !strings.Contains(err.Error(), "--access-key") {
		t.Fatalf("expected bucket flag error, got %v", err)
	}
	if n := s3.accepted(); n != 0 {
		t.Fatalf("connected to MinIO %d time(s)", n)
	}
	if srv.strains != 0 || srv.annotations != 0 {
		t.Fatalf("unexpected RPC counts: strains=%d annotations=%d", srv.strains, srv.annotations)
	}

	// Control: with all the bucket flags, the run does reach the fake S3 server,
	// so the zero count above is not an artifact of a lazy client.
	ctlErr := newCreateStrainsTestCommand().Run(
		context.Background(),
		bucketArgs(host, port, s3Host, s3Port, "--access-key", "k", "--secret-key", "s"),
	)
	if s3.accepted() == 0 {
		t.Fatalf("control run did not reach the fake S3 server: %v", ctlErr)
	}
}

func TestCreateStrainsBucketRejectsDotDirInput(t *testing.T) {
	srv := &fakeCreateStrainsServer{}
	host, port := startFakeGRPCServer(t, srv)
	s3Host, s3Port, s3 := startFakeS3(t)

	err := newCreateStrainsTestCommand().Run(
		context.Background(),
		bucketArgs(
			host, port, s3Host, s3Port,
			"--access-key", "k", "--secret-key", "s", "--input", "./new-strain.csv",
		),
	)
	if err == nil || !strings.Contains(err.Error(), "bare file name") {
		t.Fatalf("got %v, want bare file name error", err)
	}
	if n := s3.accepted(); n != 0 {
		t.Fatalf("connected to MinIO %d time(s)", n)
	}
	if srv.strains != 0 || srv.annotations != 0 {
		t.Fatalf("unexpected RPC counts: strains=%d annotations=%d", srv.strains, srv.annotations)
	}
}

func TestCreateStrainsClosesInputAfterRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	writeStrainCSV(t, in)
	srv := &fakeCreateStrainsServer{}
	host, port := startFakeGRPCServer(t, srv)

	before := openFDs(t)
	cmd := newCreateStrainsTestCommand()
	err := cmd.Run(context.Background(), []string{
		"create-strains",
		"--input", in,
		"--log-file", filepath.Join(dir, "run.log"),
		"--stock-grpc-host", host,
		"--stock-grpc-port", port,
		"--annotation-grpc-host", host,
		"--annotation-grpc-port", port,
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.strains != 1 {
		t.Fatalf("got %d strains", srv.strains)
	}
	waitForFDs(t, before)
}

// waitForFDs waits until the process holds want open file descriptors. gRPC
// closes its sockets in the background after the After hook returns.
func waitForFDs(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for openFDs(t) != want {
		if time.Now().After(deadline) {
			t.Fatalf("open file descriptors: got %d want %d", openFDs(t), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

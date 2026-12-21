package phenotype

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"buf.build/go/protovalidate"
	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const testCurator = "robert-dodson@northwestern.edu"

var recordHeader = A.From(
	"strain_id", "descriptor", "pheno_id", "assay_id", "env_id",
	"note", "pmid", "assigned_by",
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
	s.Logger = slog.Default()
	s.Options.Input = input
	s.Options.InputSource = "folder"
	s.Options.StockHost = "127.0.0.1"
	s.Options.StockPort = "9560"
	s.Options.AnnoHost = "127.0.0.1"
	s.Options.AnnoPort = "9570"
	return s
}

// readOpened opens the input stream of st as the Before hook does, runs
// ReadInput on it, and closes the stream as the After hook does.
func readOpened(st State) IOE.IOEither[error, []Record] {
	return IOE.Bracket(
		openInputStream(st),
		F.Flow3(stateL.Input.Set, En.Read(st), ReadInput),
		closeOpened,
	)
}

func closeOpened(stream io.ReadCloser, _ E.Either[error, []Record]) IOE.IOEither[error, struct{}] {
	return IOEF.Close(stream)
}

func errorLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestReadInputKeepsFileSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phenotype.csv")
	writeCSVFixture(t, path, [][]string{
		recordHeader,
		{
			"DBS0000002", "axeA2", "DDPHENO:0001068", "DDASSAY:0000007",
			"DDENVIR:0000002", "note 1", "38378453", testCurator,
		},
		{"DBS0000001", "", "DDPHENO:1", "", "", "", "0037010470", testCurator},
		{"DBS0000003", "wasA-", "DDPHENO:123456789", "", "", "note 3", "1", testCurator},
		// A duplicate row is not checked.
		{"DBS0000003", "wasA-", "DDPHENO:123456789", "", "", "note 3", "1", testCurator},
	})
	rows, err := force(readOpened(baseState(path)))
	check(t, err)
	got := A.Map(recordL.StrainID.Get)(rows)
	want := A.From("DBS0000002", "DBS0000001", "DBS0000003", "DBS0000003")
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("strain_id sequence = %v, want %v", got, want)
	}
	first := rows[0]
	if first.AssayID != "DDASSAY:0000007" || first.EnvID != "DDENVIR:0000002" ||
		first.Note != "note 1" || first.Descriptor != "axeA2" || first.AssignedBy != testCurator {
		t.Fatalf("first row = %+v", first)
	}
}

func TestReadInputValidation(t *testing.T) { //nolint:funlen
	dir := t.TempDir()
	hdr := strings.Join(recordHeader, ",")
	good := "DBS0000001,axeA2,DDPHENO:0000001,,,,37010470," + testCurator
	cases := []struct {
		name    string
		content string
		wantErr string
		wantLog []string
	}{
		{
			"bad strain_id",
			hdr + "\nDBS001,a,DDPHENO:0000001,,,,1," + testCurator + "\n",
			"1 invalid row(s)", A.From("invalid strain_id DBS001"),
		},
		{
			"blank strain_id",
			hdr + "\n,a,DDPHENO:0000001,,,,1," + testCurator + "\n",
			"1 invalid row(s)", A.From("invalid strain_id "),
		},
		{
			"bad pheno_id",
			hdr + "\nDBS0000001,a,DDPHENO:abc,,,,1," + testCurator + "\n",
			"1 invalid row(s)", A.From("invalid pheno_id DDPHENO:abc"),
		},
		{
			"bad assay_id",
			hdr + "\nDBS0000001,a,DDPHENO:0000001,DDASSAY:1,,,1," + testCurator + "\n",
			"1 invalid row(s)", A.From("invalid assay_id DDASSAY:1"),
		},
		{
			"bad env_id",
			hdr + "\nDBS0000001,a,DDPHENO:0000001,,DDENVIR:00000001,,1," + testCurator + "\n",
			"1 invalid row(s)", A.From("invalid env_id DDENVIR:00000001"),
		},
		{
			"bad pmid",
			hdr + "\nDBS0000001,a,DDPHENO:0000001,,,,000," + testCurator + "\n",
			"1 invalid row(s)", A.From("invalid pmid 000"),
		},
		{
			"bad assigned_by",
			hdr + "\nDBS0000001,a,DDPHENO:0000001,,,,1,not-email\n",
			"1 invalid row(s)", A.From(`invalid assigned_by \"not-email\"`),
		},
		{
			"all bad rows logged",
			hdr + "\n" + good + "\nDBS1,a,DDPHENO:0000001,,,,1," + testCurator +
				"\nDBS0000002,a,DDPHENO:0000001,,,,x," + testCurator + "\n",
			"2 invalid row(s)", A.From("invalid strain_id DBS1", "invalid pmid x"),
		},
		{"empty file", "", "empty CSV data", nil},
		{"wrong header", "a,b,c\n1,2,3\n", "no such column", nil},
		{"no data rows", hdr + "\n", errEmptyInput.Error(), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".csv")
			check(t, os.WriteFile(path, []byte(tc.content), 0o600))
			var logBuf bytes.Buffer
			st := baseState(path)
			st.Logger = errorLogger(&logBuf)
			_, err := force(readOpened(st))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want substring %q", err, tc.wantErr)
			}
			lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
			if len(tc.wantLog) == 0 {
				return
			}
			if len(lines) != len(tc.wantLog) {
				t.Fatalf(
					"got %d log lines, want %d: %s",
					len(lines),
					len(tc.wantLog),
					logBuf.String(),
				)
			}
			for i, want := range tc.wantLog {
				if !strings.Contains(lines[i], `"level":"ERROR"`) ||
					!strings.Contains(lines[i], want) {
					t.Fatalf("log line %d = %q, want ERROR with %q", i, lines[i], want)
				}
				if strings.Contains(err.Error(), want) {
					t.Fatalf("row error leaked into returned error: %v", err)
				}
			}
		})
	}
}

func TestReadInputStopsOnCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phenotype.csv")
	writeCSVFixture(t, path, [][]string{
		recordHeader,
		{"DBS0000001", "a", "DDPHENO:0000001", "", "", "", "1", testCurator},
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := baseState(path)
	st.Context = ctx
	_, err := force(readOpened(st))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func strainRows(ids ...string) []Record {
	return A.Map(func(id string) Record {
		return Record{
			StrainID: id, PhenoID: "DDPHENO:0000151", PMID: "37010470", AssignedBy: testCurator,
		}
	})(ids)
}

func TestCheckStrainsListsAllMissing(t *testing.T) {
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true}}
	stockClient, _ := dialFakeClients(t, stockSrv, &fakeAnnoServer{})

	st := baseState("phenotype.csv")
	st.Stock = stockClient
	st.Rows = strainRows("DBS0000001", "DBS0000002", "DBS0000001", "DBS0000003", "DBS0000002")

	_, err := force(CheckStrains(st))
	if !errors.Is(err, errMissingStrains) {
		t.Fatalf("got %v, want %v", err, errMissingStrains)
	}
	if want := "strains not found: DBS0000002, DBS0000003"; err.Error() != want {
		t.Fatalf("got %q, want %q", err.Error(), want)
	}
	want := "DBS0000001,DBS0000002,DBS0000003"
	if got := strings.Join(stockSrv.getCalls, ","); got != want {
		t.Fatalf("GetStrain calls = %s, want %s", got, want)
	}
}

func TestCheckStrainsStopsOnInternal(t *testing.T) {
	stockSrv := &fakeStockServer{forceErr: status.Error(codes.Internal, "db down")}
	stockClient, _ := dialFakeClients(t, stockSrv, &fakeAnnoServer{})

	st := baseState("phenotype.csv")
	st.Stock = stockClient
	st.Rows = strainRows("DBS0000001", "DBS0000002")

	_, err := force(CheckStrains(st))
	if err == nil || !strings.Contains(err.Error(), "get strain DBS0000001") {
		t.Fatalf("got %v, want error containing 'get strain DBS0000001'", err)
	}
	if len(stockSrv.getCalls) != 1 {
		t.Fatalf("expected stop on first error, got %d calls", len(stockSrv.getCalls))
	}
}

func TestCheckStrainsStopsOnCancel(t *testing.T) {
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true}}
	stockClient, _ := dialFakeClients(t, stockSrv, &fakeAnnoServer{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := baseState("phenotype.csv")
	st.Context = ctx
	st.Stock = stockClient
	st.Rows = strainRows("DBS0000001")

	_, err := force(CheckStrains(st))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if len(stockSrv.getCalls) != 0 {
		t.Fatalf("GetStrain called %d times after cancel", len(stockSrv.getCalls))
	}
}

func TestNewPhenotypeRequest(t *testing.T) {
	full := Record{
		StrainID:   "DBS0000001",
		PhenoID:    "DDPHENO:0001068",
		AssayID:    "DDASSAY:0000007",
		EnvID:      "DDENVIR:0000002",
		Note:       "short note",
		PMID:       "38378453",
		AssignedBy: testCurator,
	}
	req := newPhenotypeRequest(State{}, full)
	check(t, protovalidate.Validate(req))
	if req.GetData().GetType() != phenotypeResourceType {
		t.Fatalf("type = %q, want %q", req.GetData().GetType(), phenotypeResourceType)
	}
	attrs := req.GetData().GetAttributes()
	got := [7]string{
		attrs.GetEntryId(), attrs.GetPhenotype(), attrs.GetPubmedId(),
		attrs.GetEnvironment(), attrs.GetAssay(), attrs.GetNote(), attrs.GetCreatedBy(),
	}
	want := [7]string{
		"DBS0000001", "DDPHENO_0001068", "38378453",
		"DDENVIR_0000002", "DDASSAY_0000007", "short note", testCurator,
	}
	if got != want {
		t.Fatalf("attrs = %v, want %v", got, want)
	}
	minReq := newPhenotypeRequest(State{}, strainRows("DBS0000002")[0])
	check(t, protovalidate.Validate(minReq))
	minAttrs := minReq.GetData().GetAttributes()
	if minAttrs.GetEnvironment() != "" || minAttrs.GetAssay() != "" || minAttrs.GetNote() != "" {
		t.Fatalf("minimal optional fields should be empty: %+v", minAttrs)
	}
}

func TestLoadCreatesRowsAndCounts(t *testing.T) {
	annoSrv := &fakeAnnoServer{}
	_, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)
	var logBuf bytes.Buffer
	st := baseState("phenotype.csv")
	st.Logger = slog.New(slog.NewJSONHandler(&logBuf, nil))
	st.Anno = annoClient
	st.Rows = A.ArrayConcatAll(
		strainRows("DBS0000002"),
		A.Of(Record{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068",
			PMID: "38378453", AssignedBy: testCurator,
		}),
	)

	got, err := force(Load(st))
	check(t, err)
	if got.Stats.TotalPhenotypes != 2 || got.Stats.CreatedPhenotypes != 2 {
		t.Fatalf("stats = %+v, want 2 / 2", got.Stats)
	}
	if len(annoSrv.createReqs) != 2 ||
		annoSrv.createReqs[0].GetData().GetAttributes().GetEntryId() != "DBS0000002" ||
		annoSrv.createReqs[1].GetData().GetAttributes().GetPhenotype() != "DDPHENO_0001068" {
		t.Fatalf("unexpected CreatePhenotype requests: %v", annoSrv.createReqs)
	}
	if n := strings.Count(logBuf.String(), `"msg":"created phenotype","group_id":"grp-`); n != 2 {
		t.Fatalf("got %d created phenotype log lines: %s", n, logBuf.String())
	}
}

func TestLoadSkipsToleratedErrors(t *testing.T) {
	annoSrv := &fakeAnnoServer{
		obsoleteTags: map[string]bool{
			"DDPHENO_0000999": true,
			"DDASSAY_0000001": true,
		},
	}
	_, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)
	var logBuf bytes.Buffer
	st := baseState("phenotype.csv")
	st.Anno = annoClient
	st.Logger = slog.New(slog.NewJSONHandler(&logBuf, nil))
	st.Rows = []Record{
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0000151",
			PMID: "37010470", AssignedBy: testCurator,
		},
		{
			// Duplicate of row 0 -> codes.AlreadyExists
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0000151",
			PMID: "37010470", AssignedBy: testCurator,
		},
		{
			// Obsolete phenotype term -> codes.NotFound
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0000999",
			PMID: "37010470", AssignedBy: testCurator,
		},
		{
			// Obsolete assay term -> codes.NotFound
			StrainID: "DBS0000002", PhenoID: "DDPHENO:0001068",
			AssayID: "DDASSAY:0000001", PMID: "38378453", AssignedBy: testCurator,
		},
		{
			// Valid row after skipped rows -> still created
			StrainID: "DBS0000002", PhenoID: "DDPHENO:0001068",
			PMID: "38378453", AssignedBy: testCurator,
		},
	}

	got, err := force(Load(st))
	check(t, err)
	if got.Stats.TotalPhenotypes != 5 ||
		got.Stats.CreatedPhenotypes != 2 ||
		got.Stats.SkippedPhenotypes != 3 {
		t.Fatalf("stats = %+v, want 5 / 2 / 3", got.Stats)
	}
	if len(annoSrv.createReqs) != 5 {
		t.Fatalf("createReqs = %d, want 5", len(annoSrv.createReqs))
	}
	logs := logBuf.String()
	if n := strings.Count(logs, `"msg":"created phenotype"`); n != 2 {
		t.Fatalf("got %d created phenotype log lines: %s", n, logs)
	}
	if n := strings.Count(logs, `"level":"WARN","msg":"skipped phenotype"`); n != 3 {
		t.Fatalf("got %d skipped phenotype warn lines: %s", n, logs)
	}
	for _, field := range []string{
		`"strain_id":"DBS0000001"`,
		`"pheno_id":"DDPHENO:0000999"`,
		`"pmid":"37010470"`,
		`"assigned_by":"` + testCurator + `"`,
		`"error":`,
	} {
		if !strings.Contains(logs, field) {
			t.Fatalf("missing %s in logs: %s", field, logs)
		}
	}
}

func TestLoadStopsOnError(t *testing.T) {
	annoSrv := &fakeAnnoServer{failAt: 1, failErr: status.Error(codes.Internal, "db down")}
	_, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)
	var logBuf bytes.Buffer
	st := baseState("phenotype.csv")
	st.Anno = annoClient
	st.Logger = slog.New(slog.NewJSONHandler(&logBuf, nil))
	st.Rows = strainRows("DBS0000001", "DBS0000002")

	_, err := force(Load(st))
	if status.Code(err) != codes.Internal {
		t.Fatalf("got %v, want codes.Internal", err)
	}
	if len(annoSrv.createReqs) != 1 {
		t.Fatalf("createReqs = %d, want 1", len(annoSrv.createReqs))
	}
	if strings.Contains(logBuf.String(), `"msg":"skipped phenotype"`) {
		t.Fatalf("unexpected skipped phenotype log: %s", logBuf.String())
	}
}

func TestLoadStopsOnCancel(t *testing.T) {
	annoSrv := &fakeAnnoServer{}
	_, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := baseState("phenotype.csv")
	st.Context = ctx
	st.Anno = annoClient
	st.Rows = strainRows("DBS0000001")

	_, err := force(Load(st))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if len(annoSrv.createReqs) != 0 {
		t.Fatalf("createReqs = %d, want 0", len(annoSrv.createReqs))
	}
}

// trackedReader counts Close calls and can fail them.
type trackedReader struct {
	io.Reader
	closed   int
	closeErr error
}

func (r *trackedReader) Close() error {
	r.closed++
	return r.closeErr
}

func TestOpenResourcesOpensConnsAndInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phenotype.csv")
	writeCSVFixture(t, path, [][]string{
		recordHeader,
		{"DBS0000001", "a", "DDPHENO:0000001", "", "", "", "1", testCurator},
	})
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true}}
	host, port := startFakeServers(t, stockSrv, &fakeAnnoServer{})
	st := baseState(path)
	st.Options.StockHost, st.Options.StockPort = host, port
	st.Options.AnnoHost, st.Options.AnnoPort = host, port

	res, err := force(OpenResources(st, Resources{}))
	check(t, err)
	opened := WithResources(res, st)
	rows, err := force(ReadInput(opened))
	check(t, err)
	opened.Rows = rows
	_, err = force(CheckStrains(opened))
	check(t, err)
	_, err = force(CloseResources(res))
	check(t, err)
	if _, err := res.Input.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("input stream not closed: %v", err)
	}
}

func TestOpenResourcesFailures(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name   string
		update func(State) State
		want   error
		substr string
	}{
		{"missing input", stateInput.Set(filepath.Join(dir, "missing.csv")), os.ErrNotExist, ""},
		{"bad annotation host", stateAnnoHost.Set("%zz"), nil, "annotation gRPC"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "phenotype.csv")
			writeCSVFixture(t, path, A.Of(recordHeader))
			reader := &trackedReader{Reader: strings.NewReader("")}
			var r Resources
			r.Input = reader
			_, err := force(OpenResources(tc.update(baseState(path)), r))
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.substr != "" && (err == nil || !strings.Contains(err.Error(), tc.substr)) {
				t.Fatalf("got %v, want substring %q", err, tc.substr)
			}
			if reader.closed != 1 {
				t.Fatalf("earlier resource closed %d time(s), want 1", reader.closed)
			}
		})
	}
}

func closedGRPCConn(t *testing.T) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(
		"127.0.0.1:1",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	check(t, err)
	check(t, conn.Close())
	return conn
}

func TestConnectPreCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := baseState("phenotype.csv")
	st.Context = ctx
	st.Options.StockHost = "%zz"

	_, err := force(Connect(st))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestConnectClosesStockConnWhenAnnotationDialFails(t *testing.T) {
	const stockTarget = "connect-abort.invalid:1"
	cz := startChannelz(t)
	st := F.Pipe2(
		baseState("phenotype.csv"),
		stateStockHost.Set("connect-abort.invalid"),
		stateStockPort.Set("1"),
	)

	// Control: an open stock connection shows up in channelz.
	conns, err := force(connectStock(st))
	check(t, err)
	if n := openChannels(t, cz, stockTarget); n != 1 {
		t.Fatalf("control: %d open stock channel(s), want 1", n)
	}
	_, err = force(Close(conns))
	check(t, err)

	_, err = force(Connect(F.Pipe1(st, stateAnnoHost.Set("%zz"))))
	if err == nil || !strings.HasPrefix(err.Error(), "connect annotation gRPC %zz:9570: ") {
		t.Fatalf("got %v, want the annotation dial error", err)
	}
	if strings.Contains(err.Error(), "closing") {
		t.Fatalf("got %v, want no close error", err)
	}
	if n := openChannels(t, cz, stockTarget); n != 0 {
		t.Fatalf("%d stock channel(s) left open, want 0", n)
	}
}

func TestCloseJoinsErrorsAndHandlesNil(t *testing.T) {
	_, err := force(Close(Connections{}))
	check(t, err)

	stockOnly := F.Pipe1(Connections{}, F.Pipe2(t, closedGRPCConn, connsL.StockConn.Set))
	_, err = force(Close(stockOnly))
	if err == nil || !strings.Contains(err.Error(), "closing") {
		t.Fatalf("stock only: got %v, want closing error", err)
	}

	annoOnly := F.Pipe1(Connections{}, F.Pipe2(t, closedGRPCConn, connsL.AnnoConn.Set))
	_, err = force(Close(annoOnly))
	if err == nil || !strings.Contains(err.Error(), "closing") {
		t.Fatalf("anno only: got %v, want closing error", err)
	}

	_, err = force(Close(closedConns(t)))
	if err == nil || !strings.Contains(err.Error(), "closing") {
		t.Fatalf("both: got %v, want closing error", err)
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok || len(joined.Unwrap()) != 2 {
		t.Fatalf("both: got %v, want 2 joined errors", err)
	}
}

// closedConns returns Connections whose stock and annotation connections are
// already closed, so each Close fails.
func closedConns(t *testing.T) Connections {
	t.Helper()
	return F.Pipe2(
		Connections{},
		F.Pipe2(t, closedGRPCConn, connsL.StockConn.Set),
		F.Pipe2(t, closedGRPCConn, connsL.AnnoConn.Set),
	)
}

// failingResources returns Resources whose every close step fails: the input
// stream returns closeErr, and the gRPC connections and the log file are
// already closed. It also returns the input stream to count its Close calls.
func failingResources(t *testing.T, closeErr error) (Resources, *trackedReader) {
	t.Helper()
	reader := &trackedReader{Reader: strings.NewReader(""), closeErr: closeErr}
	logFile, err := os.Create(filepath.Join(t.TempDir(), "run.log"))
	check(t, err)
	check(t, logFile.Close())
	return F.Pipe3(
		Resources{},
		resourcesL.Input.Set(reader),
		F.Pipe2(t, closedConns, resourcesL.Conns.Set),
		resourcesL.LogFile.Set(logFile),
	), reader
}

func TestCloseResourcesJoinsErrors(t *testing.T) {
	closeErr := errors.New("input close failed")
	r, reader := failingResources(t, closeErr)

	_, err := force(CloseResources(r))
	if !errors.Is(err, closeErr) ||
		!strings.Contains(err.Error(), "closing") ||
		!errors.Is(err, os.ErrClosed) {
		t.Fatalf("got %v, want joined input, conn, and log file close errors", err)
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok || len(joined.Unwrap()) != 3 {
		t.Fatalf("got %v, want 3 joined step errors", err)
	}
	if reader.closed != 1 {
		t.Fatalf("input closed %d time(s), want 1", reader.closed)
	}
	_, err = force(CloseResources(Resources{}))
	check(t, err)
}

func TestResourcesAbort(t *testing.T) {
	triggerErr := errors.New("open failed")
	_, err := force(Resources{}.Abort(triggerErr))
	if !errors.Is(err, triggerErr) {
		t.Fatalf("nil resources: got %v, want %v", err, triggerErr)
	}

	closeErr := errors.New("input close failed")
	r, reader := failingResources(t, closeErr)

	_, err = force(r.Abort(triggerErr))
	if !errors.Is(err, triggerErr) ||
		!strings.Contains(err.Error(), "closing") ||
		!errors.Is(err, closeErr) ||
		!errors.Is(err, os.ErrClosed) {
		t.Fatalf("got %v, want trigger and all close errors", err)
	}
	if reader.closed != 1 {
		t.Fatalf("input closed %d time(s), want 1", reader.closed)
	}
}

func TestWithResourcesNilFields(t *testing.T) {
	got := WithResources(Resources{}, baseState("phenotype.csv"))
	if got.Stock != nil || got.Anno != nil || got.Store != nil ||
		got.Input != nil || got.Logger != nil {
		t.Fatalf("expected nil resource fields on state: %+v", got)
	}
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

// invoke runs bin with env and args, checks the exit code, and returns stdout
// and stderr.
func invoke(t *testing.T, env []string, bin string, want int, args ...string) (string, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exit.ExitCode()
	} else {
		check(t, err)
	}
	if code != want {
		t.Fatalf("exit=%d want=%d: %s%s", code, want, stdout.String(), stderr.String())
	}
	return stdout.String(), stderr.String()
}

func serviceEnv(host, port string) []string {
	return A.From(
		"STOCK_API_SERVICE_HOST="+host,
		"STOCK_API_SERVICE_PORT="+port,
		"ANNOTATION_API_SERVICE_HOST="+host,
		"ANNOTATION_API_SERVICE_PORT="+port,
	)
}

func TestProcessPrintsSummary(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true, "DBS0000002": true}}
	annoSrv := &fakeAnnoServer{}
	host, port := startFakeServers(t, stockSrv, annoSrv)
	in := filepath.Join(dir, "phenotype.csv")
	writeCSVFixture(t, in, [][]string{
		recordHeader,
		{
			"DBS0000001",
			"axeA2",
			"DDPHENO:0001068",
			"DDASSAY:0000007",
			"",
			"n",
			"38378453",
			testCurator,
		},
		{"DBS0000002", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCurator},
	})

	stdout, stderr := invoke(t, serviceEnv(host, port), bin, 0, "create-phenotypes", "--input", in)
	if stdout != "Phenotypes created: 2 / 2\nPhenotypes skipped: 0\n" {
		t.Fatalf("stdout = %q", stdout)
	}
	summary := `"msg":"create-phenotypes summary","total_phenotypes":2,"created_phenotypes":2,"skipped_phenotypes":0`
	if !strings.Contains(stderr, summary) ||
		strings.Count(stderr, `"msg":"created phenotype"`) != 2 {
		t.Fatalf("stderr = %q", stderr)
	}
	if len(annoSrv.createReqs) != 2 {
		t.Fatalf("createReqs = %d, want 2", len(annoSrv.createReqs))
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
		{"--log-file", " ", "cannot be blank"},
		{"--input-source", "remote", "expected folder"},
		{"--input", " ", "cannot be blank"},
		{"--batch", "../b1", "invalid batch name"},
		{"--s3-server-port", "0", "expected port"},
		{"--s3-bucket", " ", "cannot be blank"},
		{"--s3-bucket-path", " ", "cannot be blank"},
		{"--s3-server", " ", "cannot be blank"},
		{"--access-key", " ", "cannot be blank"},
		{"--secret-key", " ", "cannot be blank"},
		{"--phenotype-input", "phenotype.csv", "flag provided but not defined"},
		{"--created-input", "created-strain.csv", "flag provided but not defined"},
		{"--out", "loaded.csv", "flag provided but not defined"},
		{"--s3-out-path", "export", "flag provided but not defined"},
	} {
		_, stderr := invoke(t, env, bin, 1, "create-phenotypes", tc.flag, tc.value)
		if !strings.Contains(stderr, tc.want) {
			t.Fatalf("%s %q: stderr %q, want %q", tc.flag, tc.value, stderr, tc.want)
		}
	}
	_, stderr := invoke(t, env, bin, 1, "create-phenotypes", "--dry-run")
	if !strings.Contains(stderr, "flag provided but not defined") {
		t.Fatalf("--dry-run: stderr %q", stderr)
	}
}

func TestLogStatsUsesDefaultLoggerWhenNil(t *testing.T) {
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	var st State
	st.Stats.TotalPhenotypes = 3
	st.Stats.CreatedPhenotypes = 2
	st.Stats.SkippedPhenotypes = 1

	st.LogStats()
	want := `"msg":"create-phenotypes summary","total_phenotypes":3,"created_phenotypes":2,"skipped_phenotypes":1`
	if !strings.Contains(logBuf.String(), want) {
		t.Fatalf("log = %q, want %q", logBuf.String(), want)
	}
}

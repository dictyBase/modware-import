package phenotype

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"buf.build/go/protovalidate"
	E "github.com/IBM/fp-go/v2/either"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const testCurator = "robert-dodson@northwestern.edu"

var recordHeader = []string{
	"strain_id", "descriptor", "pheno_id", "assay_id", "env_id",
	"note", "pmid", "assigned_by",
}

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

type stubObjectStore struct {
	objects map[string][]byte
	putKeys []string
}

func (s *stubObjectStore) ObjectExists(_ context.Context, bucket, key string) (bool, error) {
	_, ok := s.objects[bucket+"/"+key]
	return ok, nil
}

func (s *stubObjectStore) OpenObject(_ context.Context, bucket, key string) (io.ReadCloser, error) {
	data, ok := s.objects[bucket+"/"+key]
	if !ok {
		return nil, fmt.Errorf("missing object %s/%s", bucket, key)
	}
	reader := bytes.NewReader(data)
	return io.NopCloser(reader), nil
}

func (s *stubObjectStore) PutObject(
	_ context.Context,
	bucket, key string,
	data []byte,
) error {
	s.objects[bucket+"/"+key] = slices.Clone(data)
	s.putKeys = append(s.putKeys, bucket+"/"+key)
	return nil
}

func baseState(phenoIn, createdIn, out string) State {
	var s State
	s.Context = context.Background()
	s.Options.PhenotypeInput = phenoIn
	s.Options.CreatedInput = createdIn
	s.Options.Out = out
	s.Options.InputSource = sourceFolder
	s.Options.StockHost = "127.0.0.1"
	s.Options.StockPort = "9560"
	s.Options.AnnoHost = "127.0.0.1"
	s.Options.AnnoPort = "9570"
	return s
}

func bucketState(phenoIn, createdIn, out string) State {
	s := baseState(phenoIn, createdIn, out)
	s.Options.InputSource = sourceBucket
	s.Options.S3Bucket = "dictybase"
	s.Options.S3BucketPath = "import/data/phenoannotation"
	s.Options.S3OutPath = "export/data/phenoannotation"
	s.Options.Batch = "2026-12-rdodson"
	s.Options.S3Server = "minio"
	s.Options.S3ServerPort = "9000"
	s.Options.AccessKey = "k"
	s.Options.SecretKey = "s"
	return s
}

func TestValidOptions(t *testing.T) {
	ok := baseState("phenotype.csv", "created-strain.csv", "loaded-phenotype.csv")
	_, err := E.UnwrapError(Valid(ok))
	check(t, err)

	blankCreated := stateCreatedInput.Set("")(ok)
	_, err = E.UnwrapError(Valid(blankCreated))
	check(t, err)

	bucket := bucketState("phenotype.csv", "created-strain.csv", "loaded-phenotype.csv")
	_, err = E.UnwrapError(Valid(bucket))
	check(t, err)

	_, err = E.UnwrapError(Valid(stateCreatedInput.Set("")(bucket)))
	check(t, err)

	cases := []struct {
		name string
		st   State
		want error
	}{
		{"blank phenotype input", statePhenotypeInput.Set("  ")(ok), errSpec},
		{"blank out", stateOut.Set("")(ok), errSpec},
		{"blank stock host", stateStockHost.Set("")(ok), errSpec},
		{"blank stock port", stateStockPort.Set(" ")(ok), errSpec},
		{"blank anno host", stateAnnoHost.Set("")(ok), errSpec},
		{"blank anno port", stateAnnoPort.Set("\t")(ok), errSpec},
		{"bad input source", stateInputSource.Set("ftp")(ok), errBadSource},
		{"bucket blank s3 server", stateS3Server.Set("")(bucket), errS3Spec},
		{"bucket blank s3 bucket path", stateS3BucketPath.Set("")(bucket), errS3Spec},
		{"bucket blank s3 out path", stateS3OutPath.Set("")(bucket), errS3Spec},
		{"bucket bad batch", stateBatch.Set("a/b")(bucket), errBadBatch},
		{
			"bucket path in phenotype input",
			statePhenotypeInput.Set("x/phenotype.csv")(bucket),
			errBucketName,
		},
		{
			"bucket path in created input",
			stateCreatedInput.Set("x/created-strain.csv")(bucket),
			errBucketName,
		},
		{"bucket path in out", stateOut.Set("x/out.csv")(bucket), errBucketName},
		{"out equals phenotype input", stateOut.Set("phenotype.csv")(ok), errSamePath},
		{"out equals created input", stateOut.Set("created-strain.csv")(ok), errSamePath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := E.UnwrapError(Valid(tc.st))
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReadRowsFolder(t *testing.T) {
	dir := t.TempDir()
	phenoPath := filepath.Join(dir, "phenotype.csv")
	createdPath := filepath.Join(dir, "created-strain.csv")
	outPath := filepath.Join(dir, "loaded-phenotype.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{
			"DBS0000001", "axeA2", "DDPHENO:0001068", "DDASSAY:0000007",
			"DDENVIR:0000002", "note 1", "38378453", testCurator,
		},
		{
			"DBS0000002", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCurator,
		},
	})
	writeCSVFixture(t, createdPath, [][]string{
		recordHeader,
		{
			"DBS0000099", "cpnC-", "DDPHENO:0000149", "DDASSAY:0000041",
			"", "note 3", "37070811", testCurator,
		},
	})

	rows, err := force(ReadRows(baseState(phenoPath, createdPath, outPath)))
	check(t, err)
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3", len(rows))
	}
	if rows[0].StrainID != "DBS0000001" ||
		rows[1].StrainID != "DBS0000002" ||
		rows[2].StrainID != "DBS0000099" {
		t.Fatalf("unexpected row order: %+v", rows)
	}
}

func TestReadRowsCreatedOptional(t *testing.T) {
	dir := t.TempDir()
	phenoPath := filepath.Join(dir, "phenotype.csv")
	outPath := filepath.Join(dir, "loaded-phenotype.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{"DBS0000001", "axeA2", "DDPHENO:0001068", "", "", "", "38378453", testCurator},
	})

	rows, err := force(ReadRows(baseState(phenoPath, "", outPath)))
	check(t, err)
	if len(rows) != 1 || rows[0].StrainID != "DBS0000001" {
		t.Fatalf("unexpected rows: %+v", rows)
	}

	missingPath := filepath.Join(dir, "missing.csv")
	_, err = force(ReadRows(baseState(phenoPath, missingPath, outPath)))
	if err == nil || !strings.Contains(err.Error(), "missing.csv") {
		t.Fatalf("missing created input: got %v, want error containing missing.csv", err)
	}
}

func TestReadRowsRejects(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "loaded-phenotype.csv")
	hdr := strings.Join(recordHeader, ",")

	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"bad header", "a,b,c\n1,2,3\n", "no such column"},
		{
			"bad strain_id",
			hdr + "\nBAD,axeA2,DDPHENO:0001068,,,,38378453," + testCurator + "\n",
			"row 2: invalid strain_id",
		},
		{
			"bad pheno_id",
			hdr + "\nDBS0000001,axeA2,BAD,,,,38378453," + testCurator + "\n",
			"row 2: invalid pheno_id",
		},
		{
			"bad assay_id",
			hdr + "\nDBS0000001,axeA2,DDPHENO:0001068,BAD,,,38378453," + testCurator + "\n",
			"row 2: invalid assay_id",
		},
		{
			"bad env_id",
			hdr + "\nDBS0000001,axeA2,DDPHENO:0001068,,BAD,,38378453," + testCurator + "\n",
			"row 2: invalid env_id",
		},
		{
			"bad pmid",
			hdr + "\nDBS0000001,axeA2,DDPHENO:0001068,,,,0," + testCurator + "\n",
			"row 2: invalid pmid",
		},
		{
			"bad assigned_by",
			hdr + "\nDBS0000001,axeA2,DDPHENO:0001068,,,,38378453,not-email\n",
			"row 2: invalid assigned_by",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".csv")
			check(t, os.WriteFile(p, []byte(tc.content), 0o600))
			_, err := force(ReadRows(baseState(p, "", outPath)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want substring %q", err, tc.want)
			}
		})
	}

	emptyA := filepath.Join(dir, "emptyA.csv")
	emptyB := filepath.Join(dir, "emptyB.csv")
	writeCSVFixture(t, emptyA, [][]string{recordHeader})
	writeCSVFixture(t, emptyB, [][]string{recordHeader})
	if _, err := force(
		ReadRows(baseState(emptyA, emptyB, outPath)),
	); !errors.Is(
		err,
		errEmptyInput,
	) {
		t.Fatalf("both header-only: got %v, want %v", err, errEmptyInput)
	}
}

func TestReadRowsOneFileEmpty(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "loaded-phenotype.csv")
	emptyPath := filepath.Join(dir, "empty.csv")
	onePath := filepath.Join(dir, "one.csv")
	writeCSVFixture(t, emptyPath, [][]string{recordHeader})
	writeCSVFixture(t, onePath, [][]string{
		recordHeader,
		{"DBS0000001", "axeA2", "DDPHENO:0001068", "", "", "", "38378453", testCurator},
	})

	rows, err := force(ReadRows(baseState(emptyPath, onePath, outPath)))
	check(t, err)
	if len(rows) != 1 || rows[0].StrainID != "DBS0000001" {
		t.Fatalf("empty pheno + 1 created: got %+v", rows)
	}

	rows, err = force(ReadRows(baseState(onePath, emptyPath, outPath)))
	check(t, err)
	if len(rows) != 1 || rows[0].StrainID != "DBS0000001" {
		t.Fatalf("1 pheno + empty created: got %+v", rows)
	}
}

func TestReadRowsOutIsDir(t *testing.T) {
	dir := t.TempDir()
	phenoPath := filepath.Join(dir, "phenotype.csv")
	createdPath := filepath.Join(dir, "created-strain.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{"DBS0000001", "axeA2", "DDPHENO:0001068", "", "", "", "38378453", testCurator},
	})
	writeCSVFixture(t, createdPath, [][]string{
		recordHeader,
		{"DBS0000002", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCurator},
	})

	outDir := filepath.Join(dir, "outdir")
	check(t, os.Mkdir(outDir, 0o755))
	if _, err := force(ReadRows(baseState(phenoPath, createdPath, outDir))); !errors.Is(
		err,
		errOutIsDir,
	) {
		t.Fatalf("directory out: got %v want %v", err, errOutIsDir)
	}
}

func TestReadRowsBucket(t *testing.T) {
	hdr := strings.Join(recordHeader, ",")
	store := &stubObjectStore{
		objects: map[string][]byte{
			"dictybase/import/data/phenoannotation/b1/phenotype.csv": []byte(
				hdr + "\n" +
					"DBS0000001,axeA2,DDPHENO:0001068,,,,38378453," + testCurator + "\n" +
					"DBS0000002,wasA-,DDPHENO:0000151,,,,37010470," + testCurator + "\n",
			),
			"dictybase/export/data/phenoannotation/b1/created-strain.csv": []byte(
				hdr + "\n" +
					"DBS0000099,cpnC-,DDPHENO:0000149,,,,37070811," + testCurator + "\n",
			),
		},
	}
	st := bucketState("phenotype.csv", "created-strain.csv", "loaded-phenotype.csv")
	st.Options.Batch = "b1"
	st.Store = store

	rows, err := force(ReadRows(st))
	check(t, err)
	if len(rows) != 3 ||
		rows[0].StrainID != "DBS0000001" ||
		rows[1].StrainID != "DBS0000002" ||
		rows[2].StrainID != "DBS0000099" {
		t.Fatalf("unexpected bucket rows: %+v", rows)
	}

	ensured, err := force(EnsureStore(bucketState("phenotype.csv", "", "loaded-phenotype.csv")))
	check(t, err)
	if ensured.Store == nil {
		t.Fatal("EnsureStore did not attach store")
	}
	folder, err := force(EnsureStore(baseState("phenotype.csv", "", "loaded-phenotype.csv")))
	check(t, err)
	if folder.Store != nil {
		t.Fatalf("folder mode attached store %T", folder.Store)
	}
}

func TestCheckStrainsListsAllMissing(t *testing.T) {
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true}}
	annoSrv := &fakeAnnoServer{}
	stockClient, annoClient := dialFakeClients(t, stockSrv, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{StrainID: "DBS0000001"},
		{StrainID: "DBS0000002"},
		{StrainID: "DBS0000001"},
		{StrainID: "DBS0000003"},
		{StrainID: "DBS0000002"},
	}

	_, err := force(CheckStrains(st))
	if !errors.Is(err, errMissingStrains) {
		t.Fatalf("got %v, want %v", err, errMissingStrains)
	}
	want := "strains not found: DBS0000002, DBS0000003"
	if err.Error() != want {
		t.Fatalf("got %q, want %q", err.Error(), want)
	}
	if len(stockSrv.getCalls) != 3 {
		t.Fatalf("GetStrain called %d times, want 3", len(stockSrv.getCalls))
	}
}

func TestCheckStrainsStopsOnInternal(t *testing.T) {
	stockSrv := &fakeStockServer{
		forceErr: status.Error(codes.Internal, "db down"),
	}
	annoSrv := &fakeAnnoServer{}
	stockClient, annoClient := dialFakeClients(t, stockSrv, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{StrainID: "DBS0000001"},
		{StrainID: "DBS0000002"},
	}

	_, err := force(CheckStrains(st))
	if err == nil || !strings.Contains(err.Error(), "get strain DBS0000001") {
		t.Fatalf("got %v, want error containing 'get strain DBS0000001'", err)
	}
	if len(stockSrv.getCalls) != 1 {
		t.Fatalf("expected stop on first error, got %d calls", len(stockSrv.getCalls))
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
	req := newPhenotypeRequest(full)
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

	minimal := Record{
		StrainID:   "DBS0000002",
		PhenoID:    "DDPHENO:0000151",
		PMID:       "37010470",
		AssignedBy: testCurator,
	}
	minReq := newPhenotypeRequest(minimal)
	check(t, protovalidate.Validate(minReq))
	minAttrs := minReq.GetData().GetAttributes()
	if minAttrs.GetEnvironment() != "" || minAttrs.GetAssay() != "" || minAttrs.GetNote() != "" {
		t.Fatalf("minimal optional fields should be empty: %+v", minAttrs)
	}
}

func TestLoadRowsMarksAlreadyExistsAsSkipped(t *testing.T) {
	annoSrv := &fakeAnnoServer{
		existing: map[string]bool{
			fakePhenoKey("DBS0000001", "DDPHENO_0001068", "38378453"): true,
		},
		nextRank: map[string]int64{"DBS0000001": 1},
	}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068",
			PMID: "38378453", AssignedBy: testCurator,
		},
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0000151",
			PMID: "37010470", AssignedBy: testCurator,
		},
	}

	got, err := force(LoadRows(st))
	check(t, err)
	if len(got) != 2 {
		t.Fatalf("len(report) = %d, want 2", len(got))
	}
	if got[0].Status != statusSkipped || got[0].Rank != 0 || got[0].GroupID != "" {
		t.Fatalf("row 0 = %+v, want skipped", got[0])
	}
	if got[1].Status != statusCreated || got[1].Rank != 1 || got[1].GroupID != "grp-1" {
		t.Fatalf("row 1 = %+v, want created rank 1 grp-1", got[1])
	}
}

func TestLoadRowsStopsOnNonDuplicateError(t *testing.T) {
	annoSrv := &fakeAnnoServer{
		failAt:  1,
		failErr: status.Error(codes.Internal, "db down"),
	}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068",
			PMID: "38378453", AssignedBy: testCurator,
		},
		{
			StrainID: "DBS0000002", PhenoID: "DDPHENO:0000151",
			PMID: "37010470", AssignedBy: testCurator,
		},
	}

	_, err := force(LoadRows(st))
	if err == nil || !strings.Contains(err.Error(), "load DBS0000001 DDPHENO:0001068") {
		t.Fatalf("got %v, want error containing 'load DBS0000001 DDPHENO:0001068'", err)
	}
	if len(annoSrv.createReqs) != 1 {
		t.Fatalf("createReqs = %d, want 1", len(annoSrv.createReqs))
	}
}

func TestLoadDryRunSkipsDial(t *testing.T) {
	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Options.DryRun = true
	st.Options.AnnoHost = "127.0.0.1"
	st.Options.AnnoPort = "1"
	st.Rows = []Record{
		{StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068", PMID: "111"},
		{StrainID: "DBS0000002", PhenoID: "DDPHENO:0000151", PMID: "222"},
	}

	got, err := force(Load(st))
	check(t, err)
	if len(got.Report) != 2 ||
		got.Report[0].Status != statusWouldCreate ||
		got.Report[1].Status != statusWouldCreate {
		t.Fatalf("unexpected dry-run report: %+v", got.Report)
	}
}

func TestLoadRowsStopsOnCancel(t *testing.T) {
	annoSrv := &fakeAnnoServer{}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Context = ctx
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068", PMID: "111"},
	}

	_, err := force(LoadRows(st))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if len(annoSrv.createReqs) != 0 {
		t.Fatalf("createReqs = %d, want 0", len(annoSrv.createReqs))
	}
}

func buildBinary(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "phenoannotation")
	out, err := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "../../../cmd/phenoannotation").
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

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()
	f, err := os.Open(path)
	check(t, err)
	records, err := csv.NewReader(f).ReadAll()
	check(t, err)
	check(t, f.Close())
	return records
}

func newIdempotencyFixture(t *testing.T) (*fakeAnnoServer, string, string) {
	t.Helper()
	stockSrv := &fakeStockServer{
		known: map[string]bool{"DBS0000001": true, "DBS0000002": true},
	}
	annoSrv := &fakeAnnoServer{
		existing: map[string]bool{
			fakePhenoKey("DBS0000001", "DDPHENO_0001068", "38378453"): true,
		},
		nextRank: map[string]int64{"DBS0000001": 1},
	}
	host, port := startFakeServers(t, stockSrv, annoSrv)
	return annoSrv, host, port
}

func assertReportStatuses(t *testing.T, rows [][]string, wantStatuses ...string) {
	t.Helper()
	if len(rows) != len(wantStatuses)+1 || !slices.Equal(rows[0], reportHeader) {
		t.Fatalf("unexpected report header/len: %v", rows)
	}
	for i, w := range wantStatuses {
		if rows[i+1][6] != w {
			t.Fatalf("row %d status = %q, want %q (all=%v)", i+1, rows[i+1][6], w, rows)
		}
	}
}

func TestRunTwiceIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	annoSrv, host, port := newIdempotencyFixture(t)

	phenoPath := filepath.Join(dir, "phenotype.csv")
	createdPath := filepath.Join(dir, "created-strain.csv")
	outPath := filepath.Join(dir, "out", "loaded-phenotype.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{
			"DBS0000001", "axeA2", "DDPHENO:0001068", "DDASSAY:0000007",
			"", "note 1", "38378453", testCurator,
		},
		{
			"DBS0000001", "axeA2", "DDPHENO:0000151", "", "", "note 2", "37010470", testCurator,
		},
	})
	writeCSVFixture(t, createdPath, [][]string{
		recordHeader,
		{
			"DBS0000002", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCurator,
		},
	})

	env := []string{
		"STOCK_API_SERVICE_HOST=" + host,
		"STOCK_API_SERVICE_PORT=" + port,
		"ANNOTATION_API_SERVICE_HOST=" + host,
		"ANNOTATION_API_SERVICE_PORT=" + port,
	}
	args := []string{
		"load-phenotypes",
		"--phenotype-input", phenoPath,
		"--created-input", createdPath,
		"--out", outPath,
	}

	out1 := invokeEnv(t, env, bin, 0, args...)
	if !strings.Contains(
		out1,
		"rows=3 created=2 would_create=0 skipped=1 obsolete=0 dry_run=false out="+outPath,
	) {
		t.Fatalf("unexpected run 1 summary: %q", out1)
	}
	if !strings.Contains(out1, "skipped strain_id=DBS0000001 pheno_id=DDPHENO:0001068") {
		t.Fatalf("missing skipped log line in run 1: %q", out1)
	}
	rows1 := readCSV(t, outPath)
	assertReportStatuses(t, rows1, statusSkipped, statusCreated, statusCreated)
	if rows1[2][5] != "1" || rows1[3][5] != "0" {
		t.Fatalf("unexpected run 1 ranks: %v", rows1)
	}
	groupsAfterFirst := len(annoSrv.groups)
	if groupsAfterFirst != 2 {
		t.Fatalf("groups after run 1 = %d, want 2", groupsAfterFirst)
	}

	out2 := invokeEnv(t, env, bin, 0, args...)
	if !strings.Contains(
		out2,
		"rows=3 created=0 would_create=0 skipped=3 obsolete=0 dry_run=false out="+outPath,
	) {
		t.Fatalf("unexpected run 2 summary: %q", out2)
	}
	assertReportStatuses(t, readCSV(t, outPath), statusSkipped, statusSkipped, statusSkipped)
	if len(annoSrv.groups) != groupsAfterFirst {
		t.Fatalf("run 2 created groups: got %d, want %d", len(annoSrv.groups), groupsAfterFirst)
	}
}

func TestDryRunWritesReport(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	annoSrv, host, port := newIdempotencyFixture(t)

	phenoPath := filepath.Join(dir, "phenotype.csv")
	outPath := filepath.Join(dir, "loaded-phenotype.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{"DBS0000001", "axeA2", "DDPHENO:0000151", "", "", "", "37010470", testCurator},
		{"DBS0000002", "wasA-", "DDPHENO:0000151", "", "", "", "37010470", testCurator},
	})

	env := []string{
		"STOCK_API_SERVICE_HOST=" + host,
		"STOCK_API_SERVICE_PORT=" + port,
		"ANNOTATION_API_SERVICE_HOST=" + host,
		"ANNOTATION_API_SERVICE_PORT=" + port,
	}
	msg := invokeEnv(
		t,
		env,
		bin,
		0,
		"load-phenotypes",
		"--phenotype-input", phenoPath,
		"--created-input", "",
		"--out", outPath,
		"--dry-run",
	)
	if !strings.Contains(msg, "created=0 would_create=2") {
		t.Fatalf("unexpected dry-run summary: %q", msg)
	}
	rows := readCSV(t, outPath)
	if len(rows) != 3 || rows[1][6] != statusWouldCreate || rows[2][6] != statusWouldCreate {
		t.Fatalf("unexpected dry-run report: %v", rows)
	}
	if len(annoSrv.createReqs) != 0 {
		t.Fatalf("dry run called CreatePhenotype %d times", len(annoSrv.createReqs))
	}
}

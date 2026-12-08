package phenotype

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	E "github.com/IBM/fp-go/v2/either"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const testCurator = "robert-dodson@northwestern.edu"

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

func (s *stubObjectStore) GetObject(_ context.Context, bucket, key string) ([]byte, error) {
	data, ok := s.objects[bucket+"/"+key]
	if !ok {
		return nil, fmt.Errorf("missing object %s/%s", bucket, key)
	}
	return data, nil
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
		{"bad header", "a,b,c\n1,2,3\n", "unexpected CSV header"},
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

func TestReadRowsFolderAliases(t *testing.T) {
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

	phenoLink := filepath.Join(dir, "pheno-link.csv")
	check(t, os.Symlink(phenoPath, phenoLink))
	if _, err := force(ReadRows(baseState(phenoPath, createdPath, phenoLink))); !errors.Is(
		err,
		errSamePath,
	) {
		t.Fatalf("symlink to phenotype: got %v want %v", err, errSamePath)
	}

	createdLink := filepath.Join(dir, "created-link.csv")
	check(t, os.Symlink(createdPath, createdLink))
	if _, err := force(ReadRows(baseState(phenoPath, createdPath, createdLink))); !errors.Is(
		err,
		errSamePath,
	) {
		t.Fatalf("symlink to created: got %v want %v", err, errSamePath)
	}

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

func TestResolveTerms(t *testing.T) {
	stockSrv := &fakeStockServer{}
	annoSrv := &fakeAnnoServer{
		tags: map[string]*annopb.AnnotationTag{
			termKey(ontoPhenotype, "DDPHENO:0001068"): {
				Id: "DDPHENO:0001068", Name: "decreased cell motility", Ontology: ontoPhenotype,
			},
			termKey(ontoAssay, "DDASSAY:0000007"): {
				Id: "DDASSAY:0000007", Name: "chemotaxis assay", Ontology: ontoAssay,
			},
			termKey(ontoEnv, "DDENVIR:0000002"): {
				Id: "DDENVIR:0000002", Name: "old env", Ontology: ontoEnv, IsObsolete: true,
			},
		},
	}
	stockClient, annoClient := dialFakeClients(t, stockSrv, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{PhenoID: "DDPHENO:0001068", AssayID: "DDASSAY:0000007", EnvID: ""},
		{PhenoID: "DDPHENO:0001068", AssayID: "DDASSAY:0000007", EnvID: ""},
	}

	labels, err := force(ResolveTerms(st))
	check(t, err)
	if len(labels) != 2 ||
		labels[termKey(ontoPhenotype, "DDPHENO:0001068")] != "decreased cell motility" ||
		labels[termKey(ontoAssay, "DDASSAY:0000007")] != "chemotaxis assay" {
		t.Fatalf("unexpected labels: %+v", labels)
	}
	if annoSrv.tagCalls != 2 {
		t.Fatalf("GetAnnotationTag called %d times, want 2", annoSrv.tagCalls)
	}

	st.Rows = []Record{
		{PhenoID: "DDPHENO:0001068", AssayID: "DDASSAY:0000007", EnvID: "DDENVIR:0000002"},
	}
	_, err = force(ResolveTerms(st))
	if !errors.Is(err, errBadTerms) {
		t.Fatalf("obsolete env term: got %v, want %v", err, errBadTerms)
	}
	if !strings.Contains(err.Error(), "Dicty Environment DDENVIR:0000002") {
		t.Fatalf("error %q missing bad term label", err.Error())
	}
}

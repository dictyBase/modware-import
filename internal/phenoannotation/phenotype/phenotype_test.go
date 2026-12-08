package phenotype

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"os/exec"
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

func makeTestGroup(
	rank int64,
	pheno, assay, env, pmid, note string,
) *annopb.TaggedAnnotationGroup {
	const entryID = "DBS0000001"
	items := []*annopb.TaggedAnnotationGroup_Data{
		{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId: entryID, Ontology: ontoPhenotype, Tag: pheno, Value: "novalue", Rank: rank,
			},
		},
		{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId:  entryID,
				Ontology: ontoDictyAnno,
				Tag:      tagPubmedID,
				Value:    pmid,
				Rank:     rank,
			},
		},
	}
	if assay != "" {
		items = append(items, &annopb.TaggedAnnotationGroup_Data{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId: entryID, Ontology: ontoAssay, Tag: assay, Value: "novalue", Rank: rank,
			},
		})
	}
	if env != "" {
		items = append(items, &annopb.TaggedAnnotationGroup_Data{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId: entryID, Ontology: ontoEnv, Tag: env, Value: "novalue", Rank: rank,
			},
		})
	}
	if note != "" {
		items = append(items, &annopb.TaggedAnnotationGroup_Data{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId:  entryID,
				Ontology: ontoDictyAnno,
				Tag:      tagPublicNote,
				Value:    note,
				Rank:     rank,
			},
		})
	}
	return &annopb.TaggedAnnotationGroup{GroupId: "grp-test", Data: items}
}

func TestNextRankCountsDictyAnnotation(t *testing.T) {
	if got := nextRank(nil, nil); got != 0 {
		t.Fatalf("empty nextRank = %d, want 0", got)
	}

	onlyRankZeroNote := []*annopb.TaggedAnnotationCollection_Data{
		{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId:  "DBS0000001",
				Ontology: ontoDictyAnno,
				Tag:      tagPublicNote,
				Value:    "strain note",
				Rank:     0,
			},
		},
	}
	if got := nextRank(nil, onlyRankZeroNote); got != 1 {
		t.Fatalf("rank 0 public note nextRank = %d, want 1", got)
	}

	groups := []*annopb.TaggedAnnotationGroup{
		makeTestGroup(2, "decreased motility", "", "", "33118157", ""),
	}
	annos := []*annopb.TaggedAnnotationCollection_Data{
		{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId: "DBS0000001", Ontology: ontoDictyAnno, Tag: tagPublicNote, Rank: 5,
			},
		},
		{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId: "DBS0000001", Ontology: ontoDictyAnno, Tag: "synonym", Rank: 9,
			},
		},
		{
			Attributes: &annopb.TaggedAnnotationAttributes{
				EntryId:    "DBS0000001",
				Ontology:   ontoDictyAnno,
				Tag:        "synonym",
				Rank:       20,
				IsObsolete: true,
			},
		},
	}
	if got := nextRank(groups, annos); got != 10 {
		t.Fatalf("nextRank = %d, want 10", got)
	}
}

func TestExistingKeyNormalizesPMID(t *testing.T) {
	labels := map[string]string{
		termKey(ontoPhenotype, "DDPHENO:0001068"): "decreased cell motility",
		termKey(ontoAssay, "DDASSAY:0000007"):     "chemotaxis assay",
		termKey(ontoEnv, "DDENVIR:0000002"):       "on agar",
	}
	grp := makeTestGroup(
		0,
		"decreased cell motility",
		"chemotaxis assay",
		"on agar",
		" PMID:33118157 ",
		"old note ignored",
	)
	rec := Record{
		StrainID: "DBS0000001",
		PhenoID:  "DDPHENO:0001068",
		AssayID:  "DDASSAY:0000007",
		EnvID:    "DDENVIR:0000002",
		Note:     "different note",
		PMID:     "33118157",
	}
	if existingKey(grp) != rowKey(labels, rec) {
		t.Fatalf("existingKey=%q != rowKey=%q", existingKey(grp), rowKey(labels, rec))
	}
}

func TestBuildPlanSkipsExisting(t *testing.T) {
	labels := map[string]string{
		termKey(ontoPhenotype, "DDPHENO:0000001"): "pheno A",
		termKey(ontoPhenotype, "DDPHENO:0000002"): "pheno B",
		termKey(ontoPhenotype, "DDPHENO:0000003"): "pheno C",
	}
	rowA := Record{StrainID: "DBS0000001", PhenoID: "DDPHENO:0000001", PMID: "111"}
	rowB := Record{StrainID: "DBS0000001", PhenoID: "DDPHENO:0000002", PMID: "222"}
	rowC := Record{StrainID: "DBS0000002", PhenoID: "DDPHENO:0000003", PMID: "333"}
	existing := map[string]Existing{
		"DBS0000001": {NextRank: 3, Keys: []string{rowKey(labels, rowA)}},
	}

	plan := BuildPlan([]Record{rowA, rowB, rowB, rowC}, labels, existing)
	if len(plan) != 4 {
		t.Fatalf("len(plan) = %d, want 4", len(plan))
	}
	wantStatuses := []string{statusSkipped, statusCreated, statusSkipped, statusCreated}
	wantRanks := []int64{0, 3, 0, 0}
	for i := range plan {
		if plan[i].Status != wantStatuses[i] || plan[i].Rank != wantRanks[i] {
			t.Fatalf(
				"row %d: got (%s, %d), want (%s, %d)",
				i, plan[i].Status, plan[i].Rank, wantStatuses[i], wantRanks[i],
			)
		}
	}
}

func TestBuildPlanRanksPerStrain(t *testing.T) {
	labels := map[string]string{
		termKey(ontoPhenotype, "DDPHENO:0000001"): "p1",
		termKey(ontoPhenotype, "DDPHENO:0000002"): "p2",
		termKey(ontoPhenotype, "DDPHENO:0000003"): "p3",
		termKey(ontoPhenotype, "DDPHENO:0000004"): "p4",
	}
	rows := []Record{
		{StrainID: "DBS0000001", PhenoID: "DDPHENO:0000001", PMID: "1"},
		{StrainID: "DBS0000002", PhenoID: "DDPHENO:0000002", PMID: "2"},
		{StrainID: "DBS0000001", PhenoID: "DDPHENO:0000003", PMID: "3"},
		{StrainID: "DBS0000002", PhenoID: "DDPHENO:0000004", PMID: "4"},
	}
	existing := map[string]Existing{
		"DBS0000001": {NextRank: 5},
		"DBS0000002": {NextRank: 1},
	}
	plan := BuildPlan(rows, labels, existing)
	wantRanks := []int64{5, 1, 6, 2}
	for i, w := range wantRanks {
		if plan[i].Rank != w || plan[i].Status != statusCreated {
			t.Fatalf("row %d: got (%s, %d), want (created, %d)", i, plan[i].Status, plan[i].Rank, w)
		}
	}
}

func TestReadExistingFollowsCursor(t *testing.T) {
	grp1 := makeTestGroup(1, "pheno A", "", "", "111", "")
	grp2 := makeTestGroup(4, "pheno B", "", "", "222", "")

	annoSrv := &fakeAnnoServer{
		listGroupFn: func(req *annopb.ListGroupParameters) (*annopb.TaggedAnnotationGroupCollection, error) {
			entryID := parseFilterEntryID(req.GetFilter())
			if entryID == "DBS0000002" {
				return nil, status.Error(codes.NotFound, "none")
			}
			if req.GetCursor() == 0 {
				return &annopb.TaggedAnnotationGroupCollection{
					Data: []*annopb.TaggedAnnotationGroupCollection_Data{{Group: grp1}},
					Meta: &annopb.Meta{Limit: 100, NextCursor: 7},
				}, nil
			}
			if req.GetCursor() == 7 {
				return &annopb.TaggedAnnotationGroupCollection{
					Data: []*annopb.TaggedAnnotationGroupCollection_Data{{Group: grp2}},
					Meta: &annopb.Meta{Limit: 100, NextCursor: 0},
				}, nil
			}
			return nil, status.Errorf(
				codes.InvalidArgument,
				"unexpected cursor %d",
				req.GetCursor(),
			)
		},
	}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{StrainID: "DBS0000001", PhenoID: "DDPHENO:0000001", PMID: "111"},
		{StrainID: "DBS0000002", PhenoID: "DDPHENO:0000002", PMID: "222"},
	}

	got, err := force(ReadExisting(st))
	check(t, err)

	e1 := got["DBS0000001"]
	if e1.NextRank != 5 {
		t.Fatalf("DBS0000001 NextRank = %d, want 5", e1.NextRank)
	}
	wantKeys := []string{groupKey("pheno A", "", "", "111"), groupKey("pheno B", "", "", "222")}
	if !slices.Equal(e1.Keys, wantKeys) {
		t.Fatalf("DBS0000001 Keys = %v, want %v", e1.Keys, wantKeys)
	}

	e2 := got["DBS0000002"]
	if e2.NextRank != 0 || len(e2.Keys) != 0 {
		t.Fatalf("DBS0000002 Existing = %+v, want zero", e2)
	}
}

func assertAnnoReq(
	t *testing.T,
	req *annopb.NewTaggedAnnotation,
	entryID string,
	rank int64,
	onto, tag, val string,
) {
	t.Helper()
	attrs := req.GetData().GetAttributes()
	got := [7]any{
		req.GetData().GetType(), attrs.GetEntryId(), attrs.GetRank(),
		attrs.GetCreatedBy(), attrs.GetOntology(), attrs.GetTag(), attrs.GetValue(),
	}
	want := [7]any{annoResourceType, entryID, rank, testCurator, onto, tag, val}
	if got != want {
		t.Fatalf("req = %v, want %v", got, want)
	}
}

func TestAnnotationRequests(t *testing.T) {
	full := Planned{
		Record: Record{
			StrainID:   "DBS0000001",
			PhenoID:    "DDPHENO:0001068",
			AssayID:    "DDASSAY:0000007",
			EnvID:      "DDENVIR:0000002",
			Note:       "short note",
			PMID:       "38378453",
			AssignedBy: testCurator,
		},
		Rank:   3,
		Status: statusCreated,
	}
	reqs := annotationRequests(full)
	if len(reqs) != 5 {
		t.Fatalf("full row len(reqs) = %d, want 5", len(reqs))
	}
	want := []struct{ onto, tag, val string }{
		{ontoPhenotype, "DDPHENO:0001068", termNoValue},
		{ontoAssay, "DDASSAY:0000007", termNoValue},
		{ontoEnv, "DDENVIR:0000002", termNoValue},
		{ontoDictyAnno, tagPubmedID, "38378453"},
		{ontoDictyAnno, tagPublicNote, "short note"},
	}
	for i, w := range want {
		assertAnnoReq(t, reqs[i], "DBS0000001", 3, w.onto, w.tag, w.val)
	}

	minimal := Planned{
		Record: Record{
			StrainID:   "DBS0000002",
			PhenoID:    "DDPHENO:0000151",
			PMID:       "37010470",
			AssignedBy: testCurator,
		},
		Rank:   0,
		Status: statusCreated,
	}
	minReqs := annotationRequests(minimal)
	if len(minReqs) != 2 {
		t.Fatalf("minimal row len(reqs) = %d, want 2", len(minReqs))
	}
}

func TestCreateRowPurgesOnGroupFailure(t *testing.T) {
	annoSrv := &fakeAnnoServer{failCreateGroup: true}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient

	row := Planned{
		Record: Record{
			StrainID:   "DBS0000001",
			PhenoID:    "DDPHENO:0001068",
			AssayID:    "DDASSAY:0000007",
			EnvID:      "DDENVIR:0000002",
			Note:       "a note",
			PMID:       "38378453",
			AssignedBy: testCurator,
		},
		Rank:   3,
		Status: statusCreated,
	}
	_, err := force(st.createRow(row))
	if err == nil || !strings.Contains(err.Error(), "load DBS0000001 rank 3") {
		t.Fatalf("got %v, want error containing 'load DBS0000001 rank 3'", err)
	}
	if annoSrv.createAnnoCalls != 5 {
		t.Fatalf("createAnnoCalls = %d, want 5", annoSrv.createAnnoCalls)
	}
	if len(annoSrv.deletedReqs) != 5 {
		t.Fatalf("deletedReqs = %d, want 5", len(annoSrv.deletedReqs))
	}
	for _, del := range annoSrv.deletedReqs {
		if !del.GetPurge() {
			t.Fatalf("delete request %+v did not set Purge=true", del)
		}
	}
	if len(annoSrv.groups) != 0 || len(annoSrv.annos) != 0 {
		t.Fatalf("leftover state: groups=%d annos=%d", len(annoSrv.groups), len(annoSrv.annos))
	}
}

func TestCreateRowPurgesOnMidRowFailure(t *testing.T) {
	annoSrv := &fakeAnnoServer{failCreateAnnoAt: 4}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient

	row := Planned{
		Record: Record{
			StrainID:   "DBS0000001",
			PhenoID:    "DDPHENO:0001068",
			AssayID:    "DDASSAY:0000007",
			EnvID:      "DDENVIR:0000002",
			Note:       "a note",
			PMID:       "38378453",
			AssignedBy: testCurator,
		},
		Rank:   3,
		Status: statusCreated,
	}
	st.Plan = []Planned{
		row,
		{
			Record: Record{
				StrainID:   "DBS0000002",
				PhenoID:    "DDPHENO:0000151",
				PMID:       "37010470",
				AssignedBy: testCurator,
			},
			Rank:   0,
			Status: statusCreated,
		},
	}

	_, err := force(LoadPlan(st))
	if err == nil || !strings.Contains(err.Error(), "load DBS0000001 rank 3") {
		t.Fatalf("got %v, want error containing 'load DBS0000001 rank 3'", err)
	}
	if annoSrv.createAnnoCalls != 4 {
		t.Fatalf("createAnnoCalls = %d, want 4", annoSrv.createAnnoCalls)
	}
	if annoSrv.createGroupCalls != 0 {
		t.Fatalf("createGroupCalls = %d, want 0", annoSrv.createGroupCalls)
	}
	var purgedIDs []string
	for _, del := range annoSrv.deletedReqs {
		if !del.GetPurge() {
			t.Fatalf("delete request %+v did not set Purge=true", del)
		}
		purgedIDs = append(purgedIDs, del.GetId())
	}
	wantPurged := []string{"anno-1", "anno-2", "anno-3"}
	if !slices.Equal(purgedIDs, wantPurged) {
		t.Fatalf("purgedIDs = %v, want %v", purgedIDs, wantPurged)
	}
	if len(annoSrv.annos) != 0 {
		t.Fatalf("leftover annos = %d, want 0", len(annoSrv.annos))
	}
}

func TestLoadSkipsDialWhenNothingToCreate(t *testing.T) {
	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Options.AnnoHost = "127.0.0.1"
	st.Options.AnnoPort = "1"
	st.Plan = []Planned{
		{
			Record: Record{StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068", PMID: "111"},
			Rank:   0,
			Status: statusSkipped,
		},
	}

	got, err := force(Load(st))
	check(t, err)
	if len(got.Report) != 1 || got.Report[0].Status != statusSkipped {
		t.Fatalf("unexpected report: %+v", got.Report)
	}
}

func TestLoadPlanDryRun(t *testing.T) {
	annoSrv := &fakeAnnoServer{}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Options.DryRun = true
	st.Stock = stockClient
	st.Anno = annoClient
	st.Plan = []Planned{
		{
			Record: Record{StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068", PMID: "111"},
			Rank:   0,
			Status: statusCreated,
		},
		{
			Record: Record{StrainID: "DBS0000001", PhenoID: "DDPHENO:0000151", PMID: "222"},
			Rank:   0,
			Status: statusSkipped,
		},
	}

	got, err := force(LoadPlan(st))
	check(t, err)
	if len(got) != 2 || got[0].Status != statusWouldCreate || got[1].Status != statusSkipped {
		t.Fatalf("dry run report = %+v", got)
	}
	if annoSrv.createAnnoCalls != 0 || annoSrv.createGroupCalls != 0 {
		t.Fatalf(
			"dry run made RPC calls: annos=%d groups=%d",
			annoSrv.createAnnoCalls,
			annoSrv.createGroupCalls,
		)
	}
}

func TestLoadPlanStopsOnCancel(t *testing.T) {
	annoSrv := &fakeAnnoServer{}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Context = ctx
	st.Stock = stockClient
	st.Anno = annoClient
	st.Plan = []Planned{
		{
			Record: Record{StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068", PMID: "111"},
			Rank:   0,
			Status: statusCreated,
		},
	}

	_, err := force(LoadPlan(st))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if annoSrv.createAnnoCalls != 0 {
		t.Fatalf("createAnnoCalls = %d, want 0", annoSrv.createAnnoCalls)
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
	existingGrp := makeTestGroup(
		0,
		"decreased cell motility",
		"chemotaxis assay",
		"",
		"38378453",
		"",
	)
	annoSrv := &fakeAnnoServer{
		tags: map[string]*annopb.AnnotationTag{
			termKey(ontoPhenotype, "DDPHENO:0001068"): {
				Id: "DDPHENO:0001068", Name: "decreased cell motility", Ontology: ontoPhenotype,
			},
			termKey(ontoPhenotype, "DDPHENO:0000151"): {
				Id: "DDPHENO:0000151", Name: "abolished aggregation", Ontology: ontoPhenotype,
			},
			termKey(ontoAssay, "DDASSAY:0000007"): {
				Id: "DDASSAY:0000007", Name: "chemotaxis assay", Ontology: ontoAssay,
			},
		},
		groups: []*annopb.TaggedAnnotationGroup{existingGrp},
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
		"rows=3 created=2 would_create=0 skipped=1 dry_run=false out="+outPath,
	) {
		t.Fatalf("unexpected run 1 summary: %q", out1)
	}
	rows1 := readCSV(t, outPath)
	assertReportStatuses(t, rows1, statusSkipped, statusCreated, statusCreated)
	if rows1[2][5] != "1" || rows1[3][5] != "0" {
		t.Fatalf("unexpected run 1 ranks: %v", rows1)
	}
	groupsAfterFirst := len(annoSrv.groups)
	if groupsAfterFirst != 3 {
		t.Fatalf("groups after run 1 = %d, want 3", groupsAfterFirst)
	}

	out2 := invokeEnv(t, env, bin, 0, args...)
	if !strings.Contains(
		out2,
		"rows=3 created=0 would_create=0 skipped=3 dry_run=false out="+outPath,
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
	if annoSrv.createAnnoCalls != 0 || annoSrv.createGroupCalls != 0 {
		t.Fatalf(
			"dry run called write RPCs: annos=%d groups=%d",
			annoSrv.createAnnoCalls,
			annoSrv.createGroupCalls,
		)
	}
}

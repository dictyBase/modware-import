package phenotype

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	mapset "github.com/deckarep/golang-set/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func obsoleteFixtureRows() []Record {
	return []Record{
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0000345",
			PMID: "111", AssignedBy: testCurator,
		},
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068",
			AssayID: "DDASSAY:0000007", PMID: "111", AssignedBy: testCurator,
		},
		{
			StrainID: "DBS0000002", PhenoID: "DDPHENO:0001068",
			EnvID: "DDENVIR:0000046", PMID: "222", AssignedBy: testCurator,
		},
		{
			StrainID: "DBS0000002", PhenoID: "DDPHENO:0000345",
			EnvID: "DDENVIR:0000046", PMID: "333", AssignedBy: testCurator,
		},
	}
}

func obsoleteAnnoServer() *fakeAnnoServer {
	return &fakeAnnoServer{
		obsoleteTags: map[string]bool{
			"DDPHENO_0000345": true,
			"DDENVIR_0000046": true,
		},
	}
}

func TestCheckTermsFindsObsoleteTerms(t *testing.T) {
	annoSrv := obsoleteAnnoServer()
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = obsoleteFixtureRows()

	got, err := force(CheckTerms(st))
	check(t, err)
	want := []string{"DDENVIR:0000046", "DDPHENO:0000345"}
	if !slices.Equal(mapset.Sorted(got), want) {
		t.Fatalf("obsolete = %v, want %v", mapset.Sorted(got), want)
	}
	if len(annoSrv.tagReqs) != 4 {
		t.Fatalf("GetAnnotationTag called %d times, want 4 unique terms", len(annoSrv.tagReqs))
	}
	ontologies := map[string]string{}
	for _, r := range annoSrv.tagReqs {
		ontologies[r.GetName()] = r.GetOntology()
	}
	wantOnto := map[string]string{
		"DDPHENO_0000345": phenotypeOntology,
		"DDPHENO_0001068": phenotypeOntology,
		"DDASSAY_0000007": assayOntology,
		"DDENVIR_0000046": environmentOntology,
	}
	for id, onto := range wantOnto {
		if ontologies[id] != onto {
			t.Fatalf("term %s ontology = %q, want %q", id, ontologies[id], onto)
		}
	}
}

func TestCheckTermsListsAllMissing(t *testing.T) {
	annoSrv := &fakeAnnoServer{
		missingTags: map[string]bool{"DDPHENO_9999999": true, "DDENVIR_9999999": true},
	}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{StrainID: "DBS0000001", PhenoID: "DDPHENO:9999999", PMID: "111"},
		{StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068", EnvID: "DDENVIR:9999999", PMID: "1"},
	}

	_, err := force(CheckTerms(st))
	if !errors.Is(err, errMissingTerms) {
		t.Fatalf("got %v, want %v", err, errMissingTerms)
	}
	want := "ontology terms not found: DDPHENO:9999999, DDENVIR:9999999"
	if err.Error() != want {
		t.Fatalf("got %q, want %q", err.Error(), want)
	}
}

func TestCheckTermsStopsOnInternal(t *testing.T) {
	annoSrv := &fakeAnnoServer{tagErr: status.Error(codes.Internal, "db down")}
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = obsoleteFixtureRows()

	_, err := force(CheckTerms(st))
	if err == nil || !strings.Contains(err.Error(), "get term DDPHENO:0000345") {
		t.Fatalf("got %v, want error containing 'get term DDPHENO:0000345'", err)
	}
	if len(annoSrv.tagReqs) != 1 {
		t.Fatalf("expected stop on first error, got %d calls", len(annoSrv.tagReqs))
	}
}

func TestLoadRowsSkipsObsoleteRows(t *testing.T) {
	annoSrv := obsoleteAnnoServer()
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = obsoleteFixtureRows()
	st.Obsolete = mapset.NewSet("DDPHENO:0000345", "DDENVIR:0000046")

	got, err := force(LoadRows(st))
	check(t, err)
	wantStatus := []string{statusObsolete, statusCreated, statusObsolete, statusObsolete}
	wantTerms := []string{
		"DDPHENO:0000345",
		"",
		"DDENVIR:0000046",
		"DDENVIR:0000046 DDPHENO:0000345",
	}
	for i, p := range got {
		if p.Status != wantStatus[i] || p.ObsoleteTerms != wantTerms[i] {
			t.Fatalf("row %d = %+v, want status %q terms %q", i, p, wantStatus[i], wantTerms[i])
		}
	}
	if annoSrv.createCount() != 1 {
		t.Fatalf("createReqs = %d, want 1", annoSrv.createCount())
	}
}

func TestLoadDryRunMarksObsoleteRows(t *testing.T) {
	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Options.DryRun = true
	st.Options.AnnoPort = "1"
	st.Rows = obsoleteFixtureRows()
	st.Obsolete = mapset.NewSet("DDPHENO:0000345", "DDENVIR:0000046")

	got, err := force(Load(st))
	check(t, err)
	wantStatus := []string{statusObsolete, statusWouldCreate, statusObsolete, statusObsolete}
	for i, p := range got.Report {
		if p.Status != wantStatus[i] {
			t.Fatalf("row %d status = %q, want %q", i, p.Status, wantStatus[i])
		}
	}
}

func TestRunFailsOnMissingTerm(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true}}
	annoSrv := &fakeAnnoServer{missingTags: map[string]bool{"DDPHENO_9999999": true}}
	host, port := startFakeServers(t, stockSrv, annoSrv)

	phenoPath := filepath.Join(dir, "phenotype.csv")
	outPath := filepath.Join(dir, "loaded-phenotype.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{"DBS0000001", "", "DDPHENO:9999999", "", "", "", "111", testCurator},
	})
	env := []string{
		"STOCK_API_SERVICE_HOST=" + host,
		"STOCK_API_SERVICE_PORT=" + port,
		"ANNOTATION_API_SERVICE_HOST=" + host,
		"ANNOTATION_API_SERVICE_PORT=" + port,
	}
	msg := invokeEnv(t, env, bin, 1,
		"load-phenotypes",
		"--phenotype-input", phenoPath,
		"--created-input", "",
		"--out", outPath,
	)
	if !strings.Contains(msg, "ontology terms not found: DDPHENO:9999999") {
		t.Fatalf("unexpected error output: %q", msg)
	}
	if annoSrv.createCount() != 0 {
		t.Fatalf("createReqs = %d, want 0", annoSrv.createCount())
	}
}

func TestRunSkipsObsoleteTerms(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	stockSrv := &fakeStockServer{
		known: map[string]bool{"DBS0000001": true, "DBS0000002": true},
	}
	annoSrv := obsoleteAnnoServer()
	host, port := startFakeServers(t, stockSrv, annoSrv)

	phenoPath := filepath.Join(dir, "phenotype.csv")
	outPath := filepath.Join(dir, "loaded-phenotype.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{"DBS0000001", "", "DDPHENO:0000345", "", "", "", "111", testCurator},
		{"DBS0000001", "", "DDPHENO:0001068", "", "", "", "111", testCurator},
		{"DBS0000002", "", "DDPHENO:0001068", "", "DDENVIR:0000046", "", "222", testCurator},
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
		"--created-input", "",
		"--out", outPath,
	}

	dry := invokeEnv(t, env, bin, 0, append(args, "--dry-run")...)
	if !strings.Contains(dry, "would_create=1 skipped=0 obsolete=2 dry_run=true") {
		t.Fatalf("unexpected dry-run summary: %q", dry)
	}
	if annoSrv.createCount() != 0 {
		t.Fatalf("dry run called CreatePhenotype %d times", annoSrv.createCount())
	}

	out := invokeEnv(t, env, bin, 0, args...)
	if !strings.Contains(out, "rows=3 created=1 would_create=0 skipped=0 obsolete=2") {
		t.Fatalf("unexpected summary: %q", out)
	}
	if !strings.Contains(
		out,
		`obsolete strain_id=DBS0000002 pheno_id=DDPHENO:0001068 terms="DDENVIR:0000046"`,
	) {
		t.Fatalf("missing obsolete log line: %q", out)
	}
	rows := readCSV(t, outPath)
	assertReportStatuses(t, rows, statusObsolete, statusCreated, statusObsolete)
	if rows[0][8] != "obsolete_terms" || rows[3][8] != "DDENVIR:0000046" {
		t.Fatalf("unexpected obsolete_terms column: %v", rows)
	}
}

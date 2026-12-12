package phenotype

import (
	"path/filepath"
	"strings"
	"testing"
)

func obsoleteAnnoServer() *fakeAnnoServer {
	return &fakeAnnoServer{
		obsoleteTags: map[string]bool{
			"DDPHENO_0000345": true,
			"DDENVIR_0000046": true,
		},
	}
}

func TestLoadRowsMarksNotFoundAsObsolete(t *testing.T) {
	annoSrv := obsoleteAnnoServer()
	stockClient, annoClient := dialFakeClients(t, &fakeStockServer{}, annoSrv)

	st := baseState("phenotype.csv", "", "loaded-phenotype.csv")
	st.Stock = stockClient
	st.Anno = annoClient
	st.Rows = []Record{
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0000345",
			PMID: "111", AssignedBy: testCurator,
		},
		{
			StrainID: "DBS0000001", PhenoID: "DDPHENO:0001068",
			PMID: "111", AssignedBy: testCurator,
		},
		{
			StrainID: "DBS0000002", PhenoID: "DDPHENO:0001068",
			EnvID: "DDENVIR:0000046", PMID: "222", AssignedBy: testCurator,
		},
	}

	got, err := force(LoadRows(st))
	check(t, err)
	wantStatus := []string{statusObsolete, statusCreated, statusObsolete}
	for i, p := range got {
		if p.Status != wantStatus[i] {
			t.Fatalf("row %d = %+v, want status %q", i, p, wantStatus[i])
		}
	}
	if !strings.Contains(got[0].Reason, "DDPHENO_0000345") ||
		!strings.Contains(got[2].Reason, "DDENVIR_0000046") {
		t.Fatalf("reasons do not name the obsolete tags: %+v", got)
	}
	if annoSrv.createCount() != 3 {
		t.Fatalf("createReqs = %d, want 3", annoSrv.createCount())
	}
}

func TestRunSkipsObsoleteTerms(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	stockSrv := &fakeStockServer{
		known: map[string]bool{"DBS0000001": true, "DBS0000002": true},
	}
	host, port := startFakeServers(t, stockSrv, obsoleteAnnoServer())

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
	out := invokeEnv(t, env, bin, 0,
		"load-phenotypes",
		"--phenotype-input", phenoPath,
		"--created-input", "",
		"--out", outPath,
	)
	if !strings.Contains(out, "rows=3 created=1 would_create=0 skipped=0 obsolete=2") {
		t.Fatalf("unexpected summary: %q", out)
	}
	if !strings.Contains(out, "obsolete strain_id=DBS0000002 pheno_id=DDPHENO:0001068") {
		t.Fatalf("missing obsolete log line: %q", out)
	}
	rows := readCSV(t, outPath)
	assertReportStatuses(t, rows, statusObsolete, statusCreated, statusObsolete)
	if rows[0][8] != "reason" || !strings.Contains(rows[3][8], "DDENVIR_0000046") {
		t.Fatalf("unexpected reason column: %v", rows)
	}
}

func TestRunStopsOnOtherErrors(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true}}
	annoSrv := &fakeAnnoServer{failAt: 1}
	host, port := startFakeServers(t, stockSrv, annoSrv)

	phenoPath := filepath.Join(dir, "phenotype.csv")
	writeCSVFixture(t, phenoPath, [][]string{
		recordHeader,
		{"DBS0000001", "", "DDPHENO:0001068", "", "", "", "111", testCurator},
		{"DBS0000001", "", "DDPHENO:0000151", "", "", "", "111", testCurator},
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
		"--out", filepath.Join(dir, "loaded-phenotype.csv"),
	)
	if !strings.Contains(msg, "load DBS0000001 DDPHENO:0001068") {
		t.Fatalf("unexpected error output: %q", msg)
	}
	if annoSrv.createCount() != 1 {
		t.Fatalf("createReqs = %d, want 1", annoSrv.createCount())
	}
}

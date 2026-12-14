package phenotype

import (
	"bytes"
	"encoding/csv"
	"os"
	"path"
	"path/filepath"
	"strconv"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	P "github.com/IBM/fp-go/v2/predicate"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

const (
	filePerm        os.FileMode = 0o600
	dirPerm         os.FileMode = 0o755
	summaryTemplate             = "rows={{.Rows}} created={{.Created}} " +
		"would_create={{.WouldCreate}} skipped={{.Skipped}} " +
		"obsolete={{.Obsolete}} dry_run={{.DryRun}} out={{.Out}}"
)

var (
	reportHeader = A.From(
		"strain_id", "pheno_id", "assay_id", "env_id", "pmid",
		"rank", "status", "group_id", "reason",
	)
	isWouldCreateRow = F.Flow2(plannedL.Status.Get, predord.StrEq(statusWouldCreate))
	isObsoleteRow    = F.Flow2(plannedL.Status.Get, predord.StrEq(statusObsolete))
)

func reportOutputKey(s State) string {
	return path.Join(stateS3OutPath.Get(s), stateBatch.Get(s), stateOut.Get(s))
}

func encodeCSV(rows [][]string) E.Either[error, []byte] {
	var buf bytes.Buffer
	err := csv.NewWriter(&buf).WriteAll(rows)
	return E.TryCatchError(buf.Bytes(), err)
}

func reportFields(p Planned) []string {
	r := plannedL.Record.Get(p)
	return A.From(
		recordL.StrainID.Get(r),
		recordL.PhenoID.Get(r),
		recordL.AssayID.Get(r),
		recordL.EnvID.Get(r),
		recordL.PMID.Get(r),
		strconv.FormatInt(plannedL.Rank.Get(p), 10),
		plannedL.Status.Get(p),
		plannedL.GroupID.Get(p),
		plannedL.Reason.Get(p),
	)
}

func reportRows(report []Planned) [][]string {
	return F.Pipe2(report, A.Map(reportFields), A.Prepend(reportHeader))
}

func encodeReportCSV(s State) IOE.IOEither[error, []byte] {
	return F.Pipe4(
		s,
		stateL.Report.Get,
		reportRows,
		IOE.Of[error, [][]string],
		IOE.ChainEitherK(encodeCSV),
	)
}

func writeFolderBytes(s State, data []byte) IOE.IOEither[error, []byte] {
	out := stateOut.Get(s)
	return F.Pipe3(
		data,
		IOE.Of[error, []byte],
		IOE.ChainFirst(F.Constant1[[]byte](IOEF.MkdirAll(filepath.Dir(out), dirPerm))),
		IOE.Chain(IOEF.WriteFile(out, filePerm)),
	)
}

func putS3Object(s State, data []byte) IOE.IOEither[error, []byte] {
	bucket := stateS3Bucket.Get(s)
	key := reportOutputKey(s)
	return IOE.TryCatchError(func() ([]byte, error) {
		return data, stateL.Store.Get(s).PutObject(stateL.Context.Get(s), bucket, key, data)
	})
}

func writeS3Bytes(s State, data []byte) IOE.IOEither[error, []byte] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(F.Bind2nd(putS3Object, data)),
	)
}

func writeReportBytes(s State, data []byte) IOE.IOEither[error, []byte] {
	return F.Pipe1(
		s,
		F.Pipe1(
			isBucketSource,
			P.Fold(F.Bind2nd(writeFolderBytes, data), F.Bind2nd(writeS3Bytes, data)),
		),
	)
}

// Publish checks the context and writes State.Report as CSV to the folder path
// or S3/MinIO report key, overwriting any previous report.
func Publish(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.ChainFirst(F.Flow2(encodeReportCSV, IOE.Chain(F.Bind1st(writeReportBytes, s)))),
	)
}

func countMatching(report []Planned, pred P.Predicate[Planned]) int {
	return F.Pipe2(report, A.Filter(pred), A.Size[Planned])
}

// Summarize counts each annotation outcome.
func Summarize(s State) Summary {
	report := stateL.Report.Get(s)
	return F.Pipe7(
		Summary{},
		summaryL.Rows.Set(A.Size(report)),
		summaryL.Created.Set(countMatching(report, isCreatedRow)),
		summaryL.WouldCreate.Set(countMatching(report, isWouldCreateRow)),
		summaryL.Skipped.Set(countMatching(report, isSkippedRow)),
		summaryL.Obsolete.Set(countMatching(report, isObsoleteRow)),
		summaryL.DryRun.Set(stateDryRun.Get(s)),
		summaryL.Out.Set(stateOut.Get(s)),
	)
}

// PrintSummary prints one summary line and returns the state.
func PrintSummary(s State) IO.IO[State] {
	return F.Pipe3(
		s,
		Summarize,
		IO.PrintGo[Summary](summaryTemplate),
		IO.Map(F.Constant1[Summary](s)),
	)
}

package strain

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	EQ "github.com/IBM/fp-go/v2/eq"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	T "github.com/IBM/fp-go/v2/tuple"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predfs "github.com/dictyBase/fp-go-loom/predicate/fs"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

// Column positions in new-strain.csv and the resolved output CSV.
const (
	colStrainID = iota
	colDescriptor
	colPhenoID
	colAssayID
	colEnvID
	colNote
	colPMID
	colAssignedBy
)

type statPair = T.Tuple2[O.Option[os.FileInfo], O.Option[os.FileInfo]]

const (
	csvFirstDataRow             = 2
	filePerm        os.FileMode = 0o600
	dirPerm         os.FileMode = 0o755
	summaryTemplate             = "rows={{len .Resolved}} created={{len .Created}} out={{.Options.Out}}"
)

var (
	positive   = regexp.MustCompile("^0*[1-9][0-9]*$")
	nonblank   = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	validEmail = F.Flow2(
		E.Eitherize1(mail.ParseAddress),
		E.IsRight[error, *mail.Address],
	)
	liveState = E.FromError(contextError)

	requiredOptions = F.Pipe5(
		F.Flow2(stateInput.Get, nonblank),
		P.And(F.Flow2(stateOut.Get, nonblank)),
		P.And(F.Flow2(stateHost.Get, nonblank)),
		P.And(F.Flow2(statePort.Get, nonblank)),
		P.And(F.Flow2(stateDepositor.Get, nonblank)),
		P.And(F.Flow2(stateSpecies.Get, nonblank)),
	)
	validDepositor = F.Flow2(stateDepositor.Get, validEmail)
	distinctFiles  = P.Not(F.Flow2(
		O.SequenceTuple2[os.FileInfo, os.FileInfo],
		O.Exists(sameFilePair),
	))
	outNotDir = P.Not(F.Flow2(
		T.Second[O.Option[os.FileInfo], O.Option[os.FileInfo]],
		O.Exists(predfs.IsDirInfo),
	))

	recordHeader = []string{
		"strain_id", "descriptor", "pheno_id", "assay_id", "env_id",
		"note", "pmid", "assigned_by",
	}
	headerEq          = A.StrictEquals[string]()
	isRecordHeader    = F.Pipe1(recordHeader, EQ.Equals(headerEq))
	blankStrainID     = F.Flow2(recordL.StrainID.Get, Str.IsEmpty)
	nonblankDesc      = F.Flow2(recordL.Descriptor.Get, nonblank)
	validRecordPMID   = F.Flow2(recordL.PMID.Get, positive.MatchString)
	validRecordAuthor = F.Flow2(recordL.AssignedBy.Get, validEmail)
)

func contextError(s State) error { return stateL.Context.Get(s).Err() }

func sameCleanPath(a, b string) bool {
	return predord.StringEq.Equals(filepath.Clean(a), filepath.Clean(b))
}

func distinctPaths(s State) bool {
	return F.Pipe1(
		stateOut.Get(s),
		P.Not(F.Bind1st(sameCleanPath, stateInput.Get(s))),
	)
}

// Valid checks options before any file or network access.
func Valid(s State) E.Either[error, State] {
	return F.Pipe7(
		s,
		E.FromPredicate(requiredOptions, F.Constant1[State](errSpec)),
		E.Chain(E.FromPredicate(validSource, F.Constant1[State](errBadSource))),
		E.Chain(E.FromPredicate(validS3IfBucket, F.Constant1[State](errS3Spec))),
		E.Chain(E.FromPredicate(bareNamesIfBucket, F.Constant1[State](errBucketName))),
		E.Chain(E.FromPredicate(validBatchIfBucket, F.Constant1[State](errBadBatch))),
		E.Chain(E.FromPredicate(validDepositor, F.Constant1[State](errBadDepositor))),
		E.Chain(E.FromPredicate(distinctPaths, F.Constant1[State](errSamePath))),
	)
}

func cellAt(cells []string, i int) string {
	return F.Pipe2(cells, A.Lookup[string](i), O.GetOrElse(F.Constant("")))
}

func decodeCSV(data []byte) E.Either[error, [][]string] {
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	return E.TryCatchError(rows, err)
}

func encodeCSV(rows [][]string) E.Either[error, []byte] {
	var buf bytes.Buffer
	err := csv.NewWriter(&buf).WriteAll(rows)
	return E.TryCatchError(buf.Bytes(), err)
}

func decodeHeader(cells []string) E.Either[error, []string] {
	return F.Pipe1(
		cells,
		E.FromPredicate(isRecordHeader, F.Constant1[[]string](errBadHeader)),
	)
}

func toRecord(cols []string) Record {
	return F.Pipe8(
		Record{},
		recordL.StrainID.Set(cellAt(cols, colStrainID)),
		recordL.Descriptor.Set(cellAt(cols, colDescriptor)),
		recordL.PhenoID.Set(cellAt(cols, colPhenoID)),
		recordL.AssayID.Set(cellAt(cols, colAssayID)),
		recordL.EnvID.Set(cellAt(cols, colEnvID)),
		recordL.Note.Set(cellAt(cols, colNote)),
		recordL.PMID.Set(cellAt(cols, colPMID)),
		recordL.AssignedBy.Set(cellAt(cols, colAssignedBy)),
	)
}

func rowHasStrainErr(line int, r Record) error {
	return fmt.Errorf("row %d: strain_id must be empty, got %q", line, recordL.StrainID.Get(r))
}

func rowMissingDescErr(line int, _ Record) error {
	return fmt.Errorf("row %d: missing descriptor", line)
}

func rowBadPMIDErr(line int, r Record) error {
	return fmt.Errorf("row %d: invalid pmid %q", line, recordL.PMID.Get(r))
}

func rowBadAuthorErr(line int, r Record) error {
	return fmt.Errorf("row %d: invalid assigned_by %q", line, recordL.AssignedBy.Get(r))
}

func validateRow(idx int, cols []string) E.Either[error, Record] {
	line := idx + csvFirstDataRow
	return F.Pipe5(
		cols,
		toRecord,
		E.FromPredicate(blankStrainID, F.Bind1st(rowHasStrainErr, line)),
		E.Chain(E.FromPredicate(nonblankDesc, F.Bind1st(rowMissingDescErr, line))),
		E.Chain(E.FromPredicate(validRecordPMID, F.Bind1st(rowBadPMIDErr, line))),
		E.Chain(E.FromPredicate(validRecordAuthor, F.Bind1st(rowBadAuthorErr, line))),
	)
}

func parseDataRows(rows [][]string, _ []string) E.Either[error, []Record] {
	return F.Pipe3(
		rows,
		A.SliceRight[[]string](1),
		E.FromPredicate(predarrays.IsNonEmpty[[]string](), F.Constant1[[][]string](errEmptyInput)),
		E.Chain(E.TraverseArrayWithIndex(validateRow)),
	)
}

func parseCSVRows(rows [][]string) E.Either[error, []Record] {
	return F.Pipe4(
		rows,
		A.Head[[]string],
		E.FromOption[[]string](F.Constant(errNoHeader)),
		E.Chain(decodeHeader),
		E.Chain(F.Bind1st(parseDataRows, rows)),
	)
}

func inputReadError(path string, err error) error {
	return fmt.Errorf("input %s: %w", path, err)
}

// statTarget returns the file info of an existing path, or None when the
// path cannot be stat'ed (for example, an --out file that does not exist yet).
func statTarget(name string) IO.IO[O.Option[os.FileInfo]] {
	return F.Pipe2(
		name,
		IOEF.Stat,
		IO.Map(E.ToOption[error, os.FileInfo]),
	)
}

func sameFilePair(t T.Tuple2[os.FileInfo, os.FileInfo]) bool {
	return os.SameFile(t.F1, t.F2)
}

// rejectAliasedOut fails with errSamePath when --out already names the same
// file as --input through a path alias, a symlink, or a hard link, and with
// errOutIsDir when --out names an existing directory.
func rejectAliasedOut(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		IO.SequenceT2(statTarget(stateInput.Get(s)), statTarget(stateOut.Get(s))),
		IOE.FromIO[error, statPair],
		IOE.ChainEitherK(E.FromPredicate(distinctFiles, F.Constant1[statPair](errSamePath))),
		IOE.ChainEitherK(E.FromPredicate(outNotDir, F.Constant1[statPair](errOutIsDir))),
		IOE.Map[error](F.Constant1[statPair](s)),
	)
}

func readFolderBytes(s State) IOE.IOEither[error, []byte] {
	return F.Pipe2(
		s,
		rejectAliasedOut,
		IOE.Chain(F.Constant1[State](IOEF.ReadFile(stateInput.Get(s)))),
	)
}

// ReadInput checks the context, reads the input CSV from folder or S3/MinIO,
// validates header and rows, and returns the parsed records.
func ReadInput(s State) IOE.IOEither[error, []Record] {
	src := stateInput.Get(s)
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(isBucketSource, P.Fold(readFolderBytes, readS3Bytes))),
		IOE.ChainEitherK(F.Flow2(decodeCSV, E.Chain(parseCSVRows))),
		IOE.MapLeft[[]Record](F.Bind1st(inputReadError, src)),
	)
}

func recordFields(r Record) []string {
	return []string{
		recordL.StrainID.Get(r),
		recordL.Descriptor.Get(r),
		recordL.PhenoID.Get(r),
		recordL.AssayID.Get(r),
		recordL.EnvID.Get(r),
		recordL.Note.Get(r),
		recordL.PMID.Get(r),
		recordL.AssignedBy.Get(r),
	}
}

func recordRows(records []Record) [][]string {
	return F.Pipe2(records, A.Map(recordFields), A.Prepend(recordHeader))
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

func writeTargetBytes(s State, data []byte) IOE.IOEither[error, []byte] {
	return F.Pipe1(
		s,
		F.Pipe1(
			isBucketSource,
			P.Fold(F.Bind2nd(writeFolderBytes, data), F.Bind2nd(writeS3Bytes, data)),
		),
	)
}

func writeResolvedCSV(s State) IOE.IOEither[error, []byte] {
	return F.Pipe4(
		s,
		stateL.Resolved.Get,
		recordRows,
		IOE.Of[error, [][]string],
		IOE.ChainEitherK(encodeCSV),
	)
}

// Publish checks the context and writes the resolved CSV to the local folder
// or to S3/MinIO according to --input-source.
func Publish(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.ChainFirst(F.Flow2(writeResolvedCSV, IOE.Chain(F.Bind1st(writeTargetBytes, s)))),
	)
}

// PrintSummary prints one summary line and returns the state.
func PrintSummary(s State) IO.IO[State] {
	return F.Pipe1(s, IO.PrintGo[State](summaryTemplate))
}

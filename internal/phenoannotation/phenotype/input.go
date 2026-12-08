package phenotype

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/mail"
	"os"
	"path"
	"regexp"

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
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
)

// Column positions in phenotype.csv and created-strain.csv.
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

const csvFirstDataRow = 2

type (
	statPair = T.Tuple2[O.Option[os.FileInfo], O.Option[os.FileInfo]]
	rowRef   = T.Tuple2[string, int]
)

var (
	liveState    = E.FromError(contextError)
	hasStore     = F.Flow2(stateL.Store.Get, P.IsNonZero[objstore.Store]())
	needsMinio   = F.Pipe1(isBucketSource, P.And(P.Not(hasStore)))
	requireStore = E.FromPredicate(hasStore, F.Constant1[State](errNoStore))

	dbsIDPattern   = regexp.MustCompile("^DBS[0-9]{7}$")
	phenoIDPattern = regexp.MustCompile("^DDPHENO:[0-9]{7}$")
	assayIDPattern = regexp.MustCompile("^DDASSAY:[0-9]{7}$")
	envIDPattern   = regexp.MustCompile("^DDENVIR:[0-9]{7}$")
	positivePMID   = regexp.MustCompile("^0*[1-9][0-9]*$")
	validEmail     = F.Flow2(
		E.Eitherize1(mail.ParseAddress),
		E.IsRight[error, *mail.Address],
	)

	recordHeader = []string{
		"strain_id", "descriptor", "pheno_id", "assay_id", "env_id",
		"note", "pmid", "assigned_by",
	}
	headerEq          = A.StrictEquals[string]()
	isRecordHeader    = F.Pipe1(recordHeader, EQ.Equals(headerEq))
	validRecordStrain = F.Flow2(recordL.StrainID.Get, dbsIDPattern.MatchString)
	validRecordPheno  = F.Flow2(recordL.PhenoID.Get, phenoIDPattern.MatchString)
	validRecordAssay  = F.Flow2(
		recordL.AssayID.Get,
		F.Pipe1(Str.IsEmpty, P.Or(assayIDPattern.MatchString)),
	)
	validRecordEnv = F.Flow2(
		recordL.EnvID.Get,
		F.Pipe1(Str.IsEmpty, P.Or(envIDPattern.MatchString)),
	)
	validRecordPMID   = F.Flow2(recordL.PMID.Get, positivePMID.MatchString)
	validRecordAuthor = F.Flow2(recordL.AssignedBy.Get, validEmail)

	distinctFiles = P.Not(F.Flow2(
		O.SequenceTuple2[os.FileInfo, os.FileInfo],
		O.Exists(sameFilePair),
	))
	outNotDir = P.Not(F.Flow2(
		T.Second[O.Option[os.FileInfo], O.Option[os.FileInfo]],
		O.Exists(predfs.IsDirInfo),
	))
)

func contextError(s State) error { return stateL.Context.Get(s).Err() }

func phenotypeInputKey(s State) string {
	return path.Join(stateS3BucketPath.Get(s), stateBatch.Get(s), statePhenotypeInput.Get(s))
}

func createdInputKey(s State) string {
	return path.Join(stateS3OutPath.Get(s), stateBatch.Get(s), stateCreatedInput.Get(s))
}

func attachMinioStore(s State) IOE.IOEither[error, State] {
	return F.Pipe2(
		s,
		IOE.Of[error, State],
		IOE.ApS(
			stateL.Store.Set,
			objstore.Dial(
				stateS3Server.Get(s),
				stateS3Port.Get(s),
				stateAccessKey.Get(s),
				stateSecretKey.Get(s),
			),
		),
	)
}

// EnsureStore initializes the MinIO Store when --input-source is bucket
// and no store was injected. In folder mode it returns the state unchanged.
func EnsureStore(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(needsMinio, P.Fold(IOE.Of[error, State], attachMinioStore))),
	)
}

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

func rejectAliasedPair(inPath, outPath string) IOE.IOEither[error, statPair] {
	return F.Pipe3(
		IO.SequenceT2(statTarget(inPath), statTarget(outPath)),
		IOE.FromIO[error, statPair],
		IOE.ChainEitherK(E.FromPredicate(distinctFiles, F.Constant1[statPair](errSamePath))),
		IOE.ChainEitherK(E.FromPredicate(outNotDir, F.Constant1[statPair](errOutIsDir))),
	)
}

func rejectCreatedAlias(s State) IOE.IOEither[error, State] {
	return F.Pipe2(
		s,
		IOE.Of[error, State],
		IOE.ChainFirst(F.Constant1[State](
			rejectAliasedPair(stateCreatedInput.Get(s), stateOut.Get(s)),
		)),
	)
}

func rejectFolderAliases(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainFirst(F.Constant1[State](
			rejectAliasedPair(statePhenotypeInput.Get(s), stateOut.Get(s)),
		)),
		IOE.Chain(F.Pipe1(hasCreatedInput, P.Fold(IOE.Of[error, State], rejectCreatedAlias))),
	)
}

func getS3Object(key string, s State) IOE.IOEither[error, []byte] {
	bucket := stateS3Bucket.Get(s)
	return IOE.TryCatchError(func() ([]byte, error) {
		return stateL.Store.Get(s).GetObject(stateL.Context.Get(s), bucket, key)
	})
}

func readS3Bytes(key string, s State) IOE.IOEither[error, []byte] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(F.Bind1st(getS3Object, key)),
	)
}

func cellAt(cells []string, i int) string {
	return F.Pipe2(cells, A.Lookup[string](i), O.GetOrElse(F.Constant("")))
}

func decodeCSV(data []byte) E.Either[error, [][]string] {
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	return E.TryCatchError(rows, err)
}

func checkHeader(rows [][]string) E.Either[error, [][]string] {
	return F.Pipe4(
		rows,
		A.Head[[]string],
		E.FromOption[[]string](F.Constant(errNoHeader)),
		E.Chain(E.FromPredicate(isRecordHeader, F.Constant1[[]string](errBadHeader))),
		E.Map[error](F.Constant1[[]string](rows)),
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

func badStrainErr(ref rowRef, r Record) error {
	return fmt.Errorf("%s row %d: invalid strain_id %q", ref.F1, ref.F2, recordL.StrainID.Get(r))
}

func badPhenoErr(ref rowRef, r Record) error {
	return fmt.Errorf("%s row %d: invalid pheno_id %q", ref.F1, ref.F2, recordL.PhenoID.Get(r))
}

func badAssayErr(ref rowRef, r Record) error {
	return fmt.Errorf("%s row %d: invalid assay_id %q", ref.F1, ref.F2, recordL.AssayID.Get(r))
}

func badEnvErr(ref rowRef, r Record) error {
	return fmt.Errorf("%s row %d: invalid env_id %q", ref.F1, ref.F2, recordL.EnvID.Get(r))
}

func badPMIDErr(ref rowRef, r Record) error {
	return fmt.Errorf("%s row %d: invalid pmid %q", ref.F1, ref.F2, recordL.PMID.Get(r))
}

func badAuthorErr(ref rowRef, r Record) error {
	return fmt.Errorf(
		"%s row %d: invalid assigned_by %q",
		ref.F1,
		ref.F2,
		recordL.AssignedBy.Get(r),
	)
}

type csvFile string

func (file csvFile) validateRow(idx int, cols []string) E.Either[error, Record] {
	ref := T.MakeTuple2(string(file), idx+csvFirstDataRow)
	return F.Pipe7(
		cols,
		toRecord,
		E.FromPredicate(validRecordStrain, F.Bind1st(badStrainErr, ref)),
		E.Chain(E.FromPredicate(validRecordPheno, F.Bind1st(badPhenoErr, ref))),
		E.Chain(E.FromPredicate(validRecordAssay, F.Bind1st(badAssayErr, ref))),
		E.Chain(E.FromPredicate(validRecordEnv, F.Bind1st(badEnvErr, ref))),
		E.Chain(E.FromPredicate(validRecordPMID, F.Bind1st(badPMIDErr, ref))),
		E.Chain(E.FromPredicate(validRecordAuthor, F.Bind1st(badAuthorErr, ref))),
	)
}

func parseDataRows(file string, rows [][]string) E.Either[error, []Record] {
	return F.Pipe2(
		rows,
		A.SliceRight[[]string](1),
		E.TraverseArrayWithIndex(csvFile(file).validateRow),
	)
}

func fileReadError(file string, err error) error {
	return fmt.Errorf("%s: %w", file, err)
}

func phenotypeSource(s State) T.Tuple2[string, string] {
	return T.MakeTuple2(statePhenotypeInput.Get(s), phenotypeInputKey(s))
}

func createdSource(s State) T.Tuple2[string, string] {
	return T.MakeTuple2(stateCreatedInput.Get(s), createdInputKey(s))
}

func readCSVSource(
	src func(State) T.Tuple2[string, string],
	s State,
) IOE.IOEither[error, []Record] {
	target := src(s)
	return F.Pipe5(
		s,
		F.Pipe1(
			isBucketSource,
			P.Fold(
				F.Constant1[State](IOEF.ReadFile(target.F1)),
				F.Bind1st(readS3Bytes, target.F2),
			),
		),
		IOE.ChainEitherK(decodeCSV),
		IOE.ChainEitherK(checkHeader),
		IOE.MapLeft[[][]string](F.Bind1st(fileReadError, target.F1)),
		IOE.ChainEitherK(F.Bind1st(parseDataRows, target.F1)),
	)
}

func concatRecords(first, second []Record) []Record {
	return A.ArrayConcatAll(first, second)
}

func appendCreatedRows(s State, phenoRows []Record) IOE.IOEither[error, []Record] {
	return F.Pipe3(
		s,
		F.Pipe1(
			hasCreatedInput,
			P.Fold(
				F.Constant1[State](IOE.Of[error]([]Record{})),
				F.Bind1st(readCSVSource, createdSource),
			),
		),
		IOE.Map[error](F.Bind1st(concatRecords, phenoRows)),
		IOE.ChainEitherK(E.FromPredicate(
			predarrays.IsNonEmpty[Record](),
			F.Constant1[[]Record](errEmptyInput),
		)),
	)
}

// ReadRows reads and validates phenotype.csv and (when non-blank)
// created-strain.csv from folder or S3/MinIO, returning phenotype rows first.
func ReadRows(s State) IOE.IOEither[error, []Record] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(isBucketSource, P.Fold(rejectFolderAliases, IOE.Of[error, State]))),
		IOE.Chain(F.Bind1st(readCSVSource, phenotypeSource)),
		IOE.Chain(F.Bind1st(appendCreatedRows, s)),
	)
}

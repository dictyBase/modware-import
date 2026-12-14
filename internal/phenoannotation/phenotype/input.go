package phenotype

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path"
	"regexp"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predfs "github.com/dictyBase/fp-go-loom/predicate/fs"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
	"github.com/nao1215/filesql"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
)

const (
	csvFirstDataRow = 2
	csvTableName    = "records"
)

// rowLocation identifies a CSV file name and 1-based line number for errors.
// fp-go:Lens
type rowLocation struct {
	file string
	line int
}

// csvTarget pairs the local file path and S3 object key of one CSV input.
// fp-go:Lens
type csvTarget struct {
	localPath string
	s3Key     string
}

var (
	rowLocationL = MakerowLocationLenses()
	csvTargetL   = MakecsvTargetLenses()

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

	outNotDir = P.Not(O.Exists(predfs.IsDirInfo))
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

func rejectOutDir(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		stateOut.Get(s),
		statTarget,
		IOE.FromIO[error, O.Option[os.FileInfo]],
		IOE.ChainEitherK(
			E.FromPredicate(outNotDir, F.Constant1[O.Option[os.FileInfo]](errOutIsDir)),
		),
		IOE.Map[error](F.Constant1[O.Option[os.FileInfo]](s)),
	)
}

func getS3Object(key string, s State) IOE.IOEither[error, io.ReadCloser] {
	bucket := stateS3Bucket.Get(s)
	return IOE.TryCatchError(func() (io.ReadCloser, error) {
		return stateL.Store.Get(s).OpenObject(stateL.Context.Get(s), bucket, key)
	})
}

func openS3Reader(key string, s State) IOE.IOEither[error, io.ReadCloser] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(F.Bind1st(getS3Object, key)),
	)
}

func openCSVDB(ctx context.Context, data io.Reader) IOE.IOEither[error, *sql.DB] {
	return IOE.TryCatchError(func() (*sql.DB, error) {
		return filesql.NewBuilder().
			AddReader(data, csvTableName, filesql.FileTypeCSV).
			Open(ctx)
	})
}

func queryCSVRecords(ctx context.Context, sqlDB *sql.DB) IOE.IOEither[error, []Record] {
	db := bun.NewDB(sqlDB, sqlitedialect.New())
	return IOE.TryCatchError(func() ([]Record, error) {
		var rows []Record
		return rows, db.NewSelect().Model(&rows).OrderExpr("rowid").Scan(ctx)
	})
}

func asReader(file *os.File) io.ReadCloser { return file }

// OpenCSV opens a local CSV for the same read path as a bucket object.
func OpenCSV(path string) IOE.IOEither[error, io.ReadCloser] {
	return F.Pipe2(path, IOEF.Open, IOE.Map[error](asReader))
}

// ReadCSV closes the input stream after filesql and Bun read the rows in file order.
func ReadCSV(
	ctx context.Context,
	source IOE.IOEither[error, io.ReadCloser],
) IOE.IOEither[error, []Record] {
	return F.Pipe1(F.Bind1st(queryReader, ctx), IOEF.Read[[]Record](source))
}

func queryReader(ctx context.Context, data io.ReadCloser) IOE.IOEither[error, []Record] {
	return F.Pipe1(
		F.Bind1st(queryCSVRecords, ctx),
		IOE.WithResource[[]Record](openCSVDB(ctx, data), IOEF.Close[*sql.DB]),
	)
}

func makeRowLocation(file string, line int) rowLocation {
	return F.Pipe2(rowLocation{}, rowLocationL.file.Set(file), rowLocationL.line.Set(line))
}

func makeCSVTarget(localPath, s3Key string) csvTarget {
	return F.Pipe2(csvTarget{}, csvTargetL.localPath.Set(localPath), csvTargetL.s3Key.Set(s3Key))
}

func badStrainErr(loc rowLocation, r Record) error {
	return fmt.Errorf(
		"%srow %d: invalid strain_id %q",
		rowLocationL.file.Get(loc),
		rowLocationL.line.Get(loc),
		recordL.StrainID.Get(r),
	)
}

func badPhenoErr(loc rowLocation, r Record) error {
	return fmt.Errorf(
		"%srow %d: invalid pheno_id %q",
		rowLocationL.file.Get(loc),
		rowLocationL.line.Get(loc),
		recordL.PhenoID.Get(r),
	)
}

func badAssayErr(loc rowLocation, r Record) error {
	return fmt.Errorf(
		"%srow %d: invalid assay_id %q",
		rowLocationL.file.Get(loc),
		rowLocationL.line.Get(loc),
		recordL.AssayID.Get(r),
	)
}

func badEnvErr(loc rowLocation, r Record) error {
	return fmt.Errorf(
		"%srow %d: invalid env_id %q",
		rowLocationL.file.Get(loc),
		rowLocationL.line.Get(loc),
		recordL.EnvID.Get(r),
	)
}

func badPMIDErr(loc rowLocation, r Record) error {
	return fmt.Errorf(
		"%srow %d: invalid pmid %q",
		rowLocationL.file.Get(loc),
		rowLocationL.line.Get(loc),
		recordL.PMID.Get(r),
	)
}

func badAuthorErr(loc rowLocation, r Record) error {
	return fmt.Errorf(
		"%srow %d: invalid assigned_by %q",
		rowLocationL.file.Get(loc),
		rowLocationL.line.Get(loc),
		recordL.AssignedBy.Get(r),
	)
}

type csvFile string

func (file csvFile) validateRecord(idx int, r Record) E.Either[error, Record] {
	loc := makeRowLocation(string(file)+" ", idx+csvFirstDataRow)
	return F.Pipe2(
		r,
		E.FromPredicate(validRecordStrain, F.Bind1st(badStrainErr, loc)),
		E.Chain(F.Bind1st(validateFields, loc)),
	)
}

// ValidateFields checks annotation fields before the stock service assigns an ID.
func ValidateFields(idx int, r Record) E.Either[error, Record] {
	return F.Pipe2(
		idx+csvFirstDataRow,
		F.Bind1st(makeRowLocation, ""),
		F.Bind2nd(validateFields, r),
	)
}

func validateFields(loc rowLocation, r Record) E.Either[error, Record] {
	return F.Pipe5(
		r,
		E.FromPredicate(validRecordPheno, F.Bind1st(badPhenoErr, loc)),
		E.Chain(E.FromPredicate(validRecordAssay, F.Bind1st(badAssayErr, loc))),
		E.Chain(E.FromPredicate(validRecordEnv, F.Bind1st(badEnvErr, loc))),
		E.Chain(E.FromPredicate(validRecordPMID, F.Bind1st(badPMIDErr, loc))),
		E.Chain(E.FromPredicate(validRecordAuthor, F.Bind1st(badAuthorErr, loc))),
	)
}

func fileReadError(file string, err error) error {
	return fmt.Errorf("%s: %w", file, err)
}

func phenotypeSource(s State) csvTarget {
	return makeCSVTarget(statePhenotypeInput.Get(s), phenotypeInputKey(s))
}

func createdSource(s State) csvTarget {
	return makeCSVTarget(stateCreatedInput.Get(s), createdInputKey(s))
}

func readCSVSource(
	src func(State) csvTarget,
	s State,
) IOE.IOEither[error, []Record] {
	target := src(s)
	localPath := csvTargetL.localPath.Get(target)
	s3Key := csvTargetL.s3Key.Get(target)
	return F.Pipe4(
		s,
		F.Pipe1(
			isBucketSource,
			P.Fold(
				F.Constant1[State](OpenCSV(localPath)),
				F.Bind1st(openS3Reader, s3Key),
			),
		),
		F.Bind1st(ReadCSV, stateL.Context.Get(s)),
		IOE.MapLeft[[]Record](F.Bind1st(fileReadError, localPath)),
		IOE.ChainEitherK(E.TraverseArrayWithIndex(csvFile(localPath).validateRecord)),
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
				F.Constant1[State](IOE.Of[error](A.Empty[Record]())),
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
// created-strain.csv from folder or S3/MinIO using filesql and bun,
// returning phenotype rows first.
func ReadRows(s State) IOE.IOEither[error, []Record] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(isBucketSource, P.Fold(rejectOutDir, IOE.Of[error, State]))),
		IOE.Chain(F.Bind1st(readCSVSource, phenotypeSource)),
		IOE.Chain(F.Bind1st(appendCreatedRows, s)),
	)
}

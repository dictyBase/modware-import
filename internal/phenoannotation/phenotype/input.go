package phenotype

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/mail"
	"os"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	ER "github.com/IBM/fp-go/v2/errors"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/nao1215/filesql"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
)

const csvTableName = "records"

// validationSQL checks every row of the phenotype CSV and keeps the file
// sequence. The rowid of the records table is the CSV row sequence.
const validationSQL = `
WITH source AS (
 SELECT
 rowid AS row_seq,
 CAST(coalesce(strain_id,'') AS TEXT) AS strain_id,
 CAST(coalesce(descriptor,'') AS TEXT) AS descriptor,
 CAST(coalesce(pheno_id,'') AS TEXT) AS pheno_id,
 CAST(coalesce(assay_id,'') AS TEXT) AS assay_id,
 CAST(coalesce(env_id,'') AS TEXT) AS env_id,
 CAST(coalesce(note,'') AS TEXT) AS note,
 CAST(coalesce(pmid,'') AS TEXT) AS pmid,
 CAST(coalesce(assigned_by,'') AS TEXT) AS assigned_by
 FROM records
)
SELECT strain_id, descriptor, pheno_id, assay_id, env_id, note, pmid, assigned_by, CASE
 WHEN strain_id NOT REGEXP '^DBS[0-9]{7}$' THEN 'invalid strain_id ' || strain_id
 WHEN pheno_id NOT REGEXP '^DDPHENO:[0-9]+$' THEN 'invalid pheno_id ' || pheno_id
 WHEN assay_id <> '' AND assay_id NOT REGEXP '^DDASSAY:[0-9]{7}$' THEN 'invalid assay_id ' || assay_id
 WHEN env_id <> '' AND env_id NOT REGEXP '^DDENVIR:[0-9]{7}$' THEN 'invalid env_id ' || env_id
 WHEN pmid NOT REGEXP '^0*[1-9][0-9]*$' THEN 'invalid pmid ' || pmid
 ELSE '' END AS row_error
FROM source
ORDER BY row_seq`

// scannedRow is one row of the validation query.
type scannedRow struct {
	Record
	RowError string
}

var (
	liveState     = E.FromError(contextError)
	isBucket      = F.Flow2(stateInputSource.Get, predord.StrEq(sourceBucket))
	validEmail    = F.Flow2(E.Eitherize1(mail.ParseAddress), E.IsRight[error, *mail.Address])
	hasNoSQLError = F.Flow2(scannedRowError.Get, Str.IsEmpty)
	hasValidEmail = F.Flow2(scannedRowAssignedBy.Get, validEmail)

	hasNoRowErrors   = F.Flow2(PR.Head[[]error, []Record], A.IsEmpty[error])
	invalidRowsError = F.Flow2(A.Size[error], ER.OnSome[int]("%d invalid row(s)"))
	requireDataRows  = E.FromPredicate(
		predarrays.IsNonEmpty[scannedRow](),
		F.Constant1[[]scannedRow](errEmptyInput),
	)
	// openInputStream opens the local input CSV. Bucket mode is not wired yet.
	openInputStream = F.Pipe1(
		isBucket,
		P.Fold(
			F.Flow2(stateInput.Get, OpenCSV),
			F.Constant1[State](IOE.Left[io.ReadCloser](errBucketMode)),
		),
	)
)

func contextError(s State) error { return stateL.Context.Get(s).Err() }

func (s State) logger() *slog.Logger {
	return F.Pipe3(
		s,
		stateL.Logger.Get,
		O.FromPredicate(P.IsNonZero[*slog.Logger]()),
		O.GetOrElse(slog.Default),
	)
}

// OpenCSVDB imports a CSV stream into the records table.
func OpenCSVDB(ctx context.Context, data io.Reader) IOE.IOEither[error, *sql.DB] {
	return IOE.TryCatchError(func() (*sql.DB, error) {
		return filesql.NewBuilder().
			AddReader(data, csvTableName, filesql.FileTypeCSV).
			Open(ctx)
	})
}

func asReader(file *os.File) io.ReadCloser { return file }

// OpenCSV opens a local CSV for the same read path as a bucket object.
func OpenCSV(path string) IOE.IOEither[error, io.ReadCloser] {
	return F.Pipe2(path, IOEF.Open, IOE.Map[error](asReader))
}

func scanRows(ctx context.Context, db *sql.DB) IOE.IOEither[error, []scannedRow] {
	dialect := sqlitedialect.New()
	query := bun.NewDB(db, dialect).NewRaw(validationSQL)
	return IOE.TryCatchError(func() ([]scannedRow, error) {
		var rows []scannedRow
		return rows, query.Scan(ctx, &rows)
	})
}

func (s State) scanValidationSQL(reader io.ReadCloser) IOE.IOEither[error, []scannedRow] {
	ctx := stateL.Context.Get(s)
	return IOE.Bracket(
		OpenCSVDB(ctx, reader),
		F.Bind1st(scanRows, ctx),
		// Close the SQLite database even if the query fails.
		F.Ignore2of2[E.Either[error, []scannedRow]](IOEF.Close[*sql.DB]),
	)
}

// queryValidatedRows reads the open input stream of s. The After hook closes
// the stream.
func queryValidatedRows(s State) IOE.IOEither[error, []scannedRow] {
	return F.Pipe2(s, stateL.Input.Get, s.scanValidationSQL)
}

func sqlValidationError(row scannedRow) error {
	rec := scannedRowRecord.Get(row)
	return fmt.Errorf(
		"%s (strain_id=%q, pheno_id=%q, pmid=%q, assigned_by=%q)",
		scannedRowError.Get(row),
		recordL.StrainID.Get(rec),
		recordL.PhenoID.Get(rec),
		recordL.PMID.Get(rec),
		recordL.AssignedBy.Get(rec),
	)
}

func emailValidationError(row scannedRow) error {
	rec := scannedRowRecord.Get(row)
	return fmt.Errorf(
		"invalid assigned_by %q (strain_id=%q, pheno_id=%q, pmid=%q)",
		recordL.AssignedBy.Get(rec),
		recordL.StrainID.Get(rec),
		recordL.PhenoID.Get(rec),
		recordL.PMID.Get(rec),
	)
}

// classifyRow returns a validation error or the valid record.
func classifyRow(row scannedRow) E.Either[error, Record] {
	return F.Pipe3(
		row,
		E.FromPredicate(hasNoSQLError, sqlValidationError),
		E.Chain(E.FromPredicate(hasValidEmail, emailValidationError)),
		E.Map[error](scannedRowRecord.Get),
	)
}

func (s State) logRowError(err error) {
	s.logger().Error(err.Error(), "input", stateInput.Get(s))
}

func (s State) logAllRowsErrors(failures []error) IOE.IOEither[[]error, []IO.Void] {
	return F.Pipe2(
		failures,
		IO.TraverseArraySeq(IO.FromConsumer(s.logRowError)),
		IOE.FromIO[[]error, []IO.Void],
	)
}

func (s State) checkRowErrors(parts PR.Pair[[]error, []Record]) IOE.IOEither[error, []Record] {
	return F.Pipe5(
		parts,
		IOE.Of[[]error, PR.Pair[[]error, []Record]],
		IOE.ChainEitherK(E.FromPredicate(hasNoRowErrors, PR.Head[[]error, []Record])),
		IOE.Map[[]error](PR.Tail[[]error, []Record]),
		IOE.TapLeft[[]Record](s.logAllRowsErrors),
		IOE.MapLeft[[]Record](invalidRowsError),
	)
}

func inputReadError(path string, err error) error {
	return fmt.Errorf("input %s: %w", path, err)
}

// ReadInput reads the open input stream of s and validates every row in file
// sequence before the first service request. It logs each bad row and fails
// when one or more rows are bad or the CSV has no data rows. It does not open
// or close the stream.
func ReadInput(s State) IOE.IOEither[error, []Record] {
	return F.Pipe7(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(queryValidatedRows),
		IOE.ChainEitherK(requireDataRows),
		IOE.Map[error](A.PartitionMap(classifyRow)),
		IOE.Chain(s.checkRowErrors),
		IOE.MapLeft[[]Record](F.Bind1st(inputReadError, stateInput.Get(s))),
	)
}

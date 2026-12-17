package strain

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/mail"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	ER "github.com/IBM/fp-go/v2/errors"
	IO "github.com/IBM/fp-go/v2/io"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	PR "github.com/IBM/fp-go/v2/pair"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"

	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
)

const validationSQL = `
WITH source AS (
 SELECT
 CAST(coalesce(strain_id,'') AS TEXT) AS strain_id,
 CAST(coalesce(descriptor,'') AS TEXT) AS descriptor,
 CAST(coalesce(pheno_id,'') AS TEXT) AS pheno_id,
 assay_id, env_id, note,
 CAST(coalesce(pmid,'') AS TEXT) AS pmid, assigned_by
 FROM records
),
curator_conflicts AS (
 SELECT descriptor, replace(group_concat(DISTINCT assigned_by), ',', ', ') AS curators
 FROM source
 WHERE descriptor NOT REGEXP '^[[:space:]\p{Z}]*$'
 GROUP BY descriptor
 HAVING COUNT(DISTINCT assigned_by) > 1
)
SELECT source.*, CASE
 WHEN source.strain_id <> '' THEN 'strain_id must be empty'
 WHEN source.descriptor REGEXP '^[[:space:]\p{Z}]*$' THEN 'missing descriptor'
 WHEN source.pheno_id NOT REGEXP '^DDPHENO:[0-9]+$' THEN 'invalid pheno_id ' || source.pheno_id
 WHEN source.pmid NOT REGEXP '^0*[1-9][0-9]*$' THEN 'invalid pmid ' || source.pmid
 WHEN curator_conflicts.curators IS NOT NULL THEN 'conflicting assigned_by values: ' || curator_conflicts.curators
 ELSE '' END AS row_error
FROM source
LEFT JOIN curator_conflicts ON source.descriptor = curator_conflicts.descriptor`

type scannedRow struct {
	Record
	RowError string
}

var (
	openInputStream = F.Pipe1(
		isBucketSource,
		P.Fold(F.Flow2(stateInput.Get, phenotype.OpenCSV), openS3Reader),
	)
	requireDataRows = E.FromPredicate(
		predarrays.IsNonEmpty[scannedRow](),
		F.Constant1[[]scannedRow](errEmptyInput),
	)
	nonblank          = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	liveState         = E.FromError(contextError)
	validEmail        = F.Flow2(E.Eitherize1(mail.ParseAddress), E.IsRight[error, *mail.Address])
	hasNoSQLError     = F.Flow2(scannedRowError.Get, Str.IsEmpty)
	hasValidEmail     = F.Flow2(scannedRowAssignedBy.Get, validEmail)
	hasNoRowErrors    = F.Flow2(PR.Head[[]error, []Record], A.IsEmpty[error])
	invalidRowsError  = F.Flow2(A.Size[error], ER.OnSome[int]("%d invalid row(s)"))
	groupByDescriptor = F.Pipe1(
		descriptorEntry,
		R.FromArrayMap[Record, string](A.Semigroup[Record]()),
	)
)

func contextError(s State) error { return StateContext.Get(s).Err() }

func scanRows(ctx context.Context, db *sql.DB) IOE.IOEither[error, []scannedRow] {
	dialect := sqlitedialect.New()
	query := bun.NewDB(db, dialect).NewRaw(validationSQL)
	return IOE.TryCatchError(func() ([]scannedRow, error) {
		var rows []scannedRow
		return rows, query.Scan(ctx, &rows)
	})
}

// closeInput releases the SQLite database even if the query fails.
func closeInput[C io.Closer](
	resource C,
	_ E.Either[error, []scannedRow],
) IOE.IOEither[error, struct{}] {
	return IOEF.Close(resource)
}

func (s State) scanValidationSQL(reader io.ReadCloser) IOE.IOEither[error, []scannedRow] {
	ctx := StateContext.Get(s)
	return IOE.Bracket(
		phenotype.OpenCSVDB(ctx, reader),
		F.Bind1st(scanRows, ctx),
		closeInput[*sql.DB],
	)
}

// queryValidatedRows reads the open input stream of s. The After hook closes
// the stream.
func queryValidatedRows(s State) IOE.IOEither[error, []scannedRow] {
	return F.Pipe2(s, stateL.Input.Get, s.scanValidationSQL)
}

// fp-go:allow-trivial-delegate builds a descriptor-keyed entry for FromArrayMap
func descriptorEntry(r Record) R.Entry[string, []Record] {
	return PR.MakePair(recordL.Descriptor.Get(r), A.Of(r))
}

func sqlValidationError(row scannedRow) error {
	rec := scannedRowRecord.Get(row)
	return fmt.Errorf(
		"%s (descriptor=%q, pheno_id=%q, pmid=%q, assigned_by=%q)",
		scannedRowError.Get(row),
		recordL.Descriptor.Get(rec),
		recordL.PhenoID.Get(rec),
		recordL.PMID.Get(rec),
		recordL.AssignedBy.Get(rec),
	)
}

func emailValidationError(row scannedRow) error {
	rec := scannedRowRecord.Get(row)
	return fmt.Errorf(
		"invalid assigned_by %q (descriptor=%q, pheno_id=%q, pmid=%q)",
		recordL.AssignedBy.Get(rec),
		recordL.Descriptor.Get(rec),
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
		E.FromPredicate(hasNoRowErrors, PR.Head[[]error, []Record]),
		E.Map[[]error](PR.Tail[[]error, []Record]),
		IOE.FromEither[[]error, []Record],
		IOE.TapLeft[[]Record](s.logAllRowsErrors),
		IOE.MapLeft[[]Record](invalidRowsError),
	)
}

func inputReadError(path string, err error) error {
	return fmt.Errorf("input %s: %w", path, err)
}

// ReadInput reads the open input stream of s, validates every row, and groups
// the valid records by descriptor before the first stock request. It does not
// open or close the stream.
func ReadInput(s State) IOE.IOEither[error, R.Record[string, []Record]] {
	return F.Pipe8(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(queryValidatedRows),
		IOE.ChainEitherK(requireDataRows),
		IOE.Map[error](A.PartitionMap(classifyRow)),
		IOE.Chain(s.checkRowErrors),
		IOE.Map[error](groupByDescriptor),
		IOE.MapLeft[R.Record[string, []Record]](
			F.Bind1st(
				inputReadError,
				stateInput.Get(s),
			),
		),
	)
}

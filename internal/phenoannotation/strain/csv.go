package strain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	PR "github.com/IBM/fp-go/v2/pair"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"

	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
)

const validationSQL = `
WITH source AS (
 SELECT rowid + 1 AS line_num,
 CAST(coalesce(strain_id,'') AS TEXT) AS strain_id,
 CAST(coalesce(descriptor,'') AS TEXT) AS descriptor,
 CAST(coalesce(pheno_id,'') AS TEXT) AS pheno_id,
 assay_id, env_id, note,
 CAST(coalesce(pmid,'') AS TEXT) AS pmid, assigned_by
 FROM records
)
SELECT source.*, CASE
 WHEN strain_id <> '' THEN 'strain_id must be empty'
 WHEN descriptor REGEXP '^[[:space:]\p{Z}]*$' THEN 'missing descriptor'
 WHEN pheno_id NOT REGEXP '^DDPHENO:[0-9]+$' THEN 'invalid pheno_id ' || pheno_id
 WHEN pmid NOT REGEXP '^0*[1-9][0-9]*$' THEN 'invalid pmid ' || pmid
 ELSE '' END AS row_error
FROM source ORDER BY line_num`

type scannedRow struct {
	Record
	LineNum  int
	RowError string
}

var (
	nonblank   = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	liveState  = E.FromError(contextError)
	validEmail = F.Flow2(E.Eitherize1(mail.ParseAddress), E.IsRight[error, *mail.Address])
)

func contextError(s State) error { return stateL.Context.Get(s).Err() }

func scanRows(ctx context.Context, db *sql.DB) IOE.IOEither[error, []scannedRow] {
	dialect := sqlitedialect.New()
	query := bun.NewDB(db, dialect).NewRaw(validationSQL)
	return IOE.TryCatchError(func() ([]scannedRow, error) {
		var rows []scannedRow
		return rows, query.Scan(ctx, &rows)
	})
}

func (s State) queryInput(reader io.ReadCloser) IOE.IOEither[error, []scannedRow] {
	ctx := stateL.Context.Get(s)
	return F.Pipe1(
		F.Bind1st(scanRows, ctx),
		IOE.WithResource[[]scannedRow](phenotype.OpenCSVDB(ctx, reader), IOEF.Close[*sql.DB]),
	)
}

func (row scannedRow) fieldError(reason string) error {
	return fmt.Errorf("row %d: %s", row.LineNum, reason)
}

func (row scannedRow) authorError(author string) error {
	return fmt.Errorf("row %d: invalid assigned_by %q", row.LineNum, author)
}

func classify(row scannedRow) E.Either[error, Record] {
	return F.Pipe4(row.RowError, E.FromPredicate(Str.IsEmpty, row.fieldError),
		E.Map[error](F.Constant1[string](row.AssignedBy)),
		E.Chain(E.FromPredicate(validEmail, row.authorError)),
		E.Map[error](F.Constant1[string](row.Record)))
}

func collectRows(rows []scannedRow) E.Either[error, []Record] {
	parts := F.Pipe1(rows, A.PartitionMap(classify))
	failures := PR.Head(parts)
	records := PR.Tail(parts)
	return E.TryCatchError(records, errors.Join(failures...))
}

func inputReadError(path string, err error) error {
	return fmt.Errorf("input %s: %w", path, err)
}

// ReadInput validates every row before the first stock request.
func ReadInput(s State) IOE.IOEither[error, []Record] {
	source := F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(
			F.Pipe1(
				isBucketSource,
				P.Fold(F.Flow2(stateInput.Get, phenotype.OpenCSV), openS3Reader),
			),
		),
	)
	return F.Pipe4(s.queryInput, IOEF.Read[[]scannedRow](source),
		IOE.ChainEitherK(
			E.FromPredicate(
				predarrays.IsNonEmpty[scannedRow](),
				F.Constant1[[]scannedRow](errEmptyInput),
			),
		),
		IOE.ChainEitherK(collectRows),
		IOE.MapLeft[[]Record](F.Bind1st(inputReadError, stateInput.Get(s))),
	)
}

package strain

import (
	"fmt"
	"strings"

	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
)

const csvFirstDataRow = 2

var (
	nonblank  = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	liveState = E.FromError(contextError)

	blankStrainID = F.Flow2(recordL.StrainID.Get, Str.IsEmpty)
	nonblankDesc  = F.Flow2(recordL.Descriptor.Get, nonblank)
)

func contextError(s State) error { return stateL.Context.Get(s).Err() }

func rowHasStrainErr(line int, r Record) error {
	return fmt.Errorf("row %d: strain_id must be empty, got %q", line, recordL.StrainID.Get(r))
}

func rowMissingDescErr(line int, _ Record) error {
	return fmt.Errorf("row %d: missing descriptor", line)
}

func validateRow(idx int, r Record) E.Either[error, Record] {
	line := idx + csvFirstDataRow
	return F.Pipe3(r,
		E.FromPredicate(blankStrainID, F.Bind1st(rowHasStrainErr, line)),
		E.Chain(E.FromPredicate(nonblankDesc, F.Bind1st(rowMissingDescErr, line))),
		E.Chain(F.Bind1st(phenotype.ValidateFields, idx)))
}

func inputReadError(path string, err error) error {
	return fmt.Errorf("input %s: %w", path, err)
}

// ReadInput validates every row before the first stock request.
func ReadInput(s State) IOE.IOEither[error, []Record] {
	return F.Pipe7(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(
			F.Pipe1(
				isBucketSource,
				P.Fold(F.Flow2(stateInput.Get, phenotype.OpenCSV), openS3Reader),
			),
		),
		F.Bind1st(phenotype.ReadCSV, stateL.Context.Get(s)),
		IOE.ChainEitherK(
			E.FromPredicate(predarrays.IsNonEmpty[Record](), F.Constant1[[]Record](errEmptyInput)),
		),
		IOE.ChainEitherK(E.TraverseArrayWithIndex(validateRow)),
		IOE.MapLeft[[]Record](F.Bind1st(inputReadError, stateInput.Get(s))),
	)
}

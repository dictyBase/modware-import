package strain

import (
	"fmt"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

func conflictingCuratorErr(desc string, curators []string) error {
	return fmt.Errorf(
		"descriptor %q has conflicting assigned_by values: %s",
		desc,
		strings.Join(curators, ", "),
	)
}

func specFromMatching(desc string, matching []Record) E.Either[error, Spec] {
	return F.Pipe5(
		matching,
		A.Map(recordL.AssignedBy.Get),
		A.Uniq(F.Identity[string]),
		E.FromPredicate(
			predarrays.LenEq[string](1),
			F.Bind1st(conflictingCuratorErr, desc),
		),
		E.Chain(F.Flow2(
			A.Head[string],
			E.FromOption[string](F.Constant(errEmptyInput)),
		)),
		E.Map[error](F.Flow2(
			specL.CreatedBy.Set,
			En.Read(F.Pipe3(
				Spec{},
				specL.Descriptor.Set(desc),
				specL.Rows.Set(matching),
				specL.Publications.Set(F.Pipe2(
					matching,
					A.Map(recordL.PMID.Get),
					A.Uniq(F.Identity[string]),
				)),
			)),
		)),
	)
}

func specForDescriptor(rows []Record, desc string) E.Either[error, Spec] {
	return F.Pipe2(
		rows,
		A.Filter(F.Flow2(recordL.Descriptor.Get, F.Bind1st(predord.StringEq.Equals, desc))),
		F.Bind1st(specFromMatching, desc),
	)
}

func buildSpecsFromRows(rows []Record) E.Either[error, []Spec] {
	return F.Pipe3(
		rows,
		A.Map(recordL.Descriptor.Get),
		A.Uniq(F.Identity[string]),
		E.TraverseArray(F.Bind1st(specForDescriptor, rows)),
	)
}

// BuildSpecs deduplicates parsed rows by exact descriptor in first-occurrence
// order, collects unique PMIDs, and rejects conflicting curators.
func BuildSpecs(s State) E.Either[error, State] {
	return F.Pipe2(
		s,
		E.Of[error, State],
		E.Bind(stateL.Specs.Set, F.Flow2(stateL.Rows.Get, buildSpecsFromRows)),
	)
}

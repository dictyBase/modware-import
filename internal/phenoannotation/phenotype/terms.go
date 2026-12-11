package phenotype

import (
	"fmt"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	L "github.com/IBM/fp-go/v2/optics/lens"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	S "github.com/IBM/fp-go/v2/string"
	mapset "github.com/deckarep/golang-set/v3"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
)

const (
	termActive   = "active"
	termObsolete = "obsolete"
	termMissing  = "missing"
)

var (
	termRefL   = MakeTermRefLenses()
	termCheckL = MakeTermCheckLenses()

	hasTermID      = F.Flow2(termRefL.ID.Get, S.IsNonEmpty)
	termCheckID    = F.Pipe1(termCheckL.Ref, L.Compose[TermCheck](termRefL.ID))
	isMissingTerm  = F.Flow2(termCheckL.Status.Get, predord.StrEq(termMissing))
	isObsoleteTerm = F.Flow2(termCheckL.Status.Get, predord.StrEq(termObsolete))

	// tagStatus maps a stored annotation tag to termObsolete or termActive.
	tagStatus = F.Pipe1(
		(*annopb.AnnotationTag).GetIsObsolete,
		P.Fold(
			F.Constant1[*annopb.AnnotationTag](termActive),
			F.Constant1[*annopb.AnnotationTag](termObsolete),
		),
	)
)

func makeTermRef(ontology, id string) TermRef {
	return F.Pipe2(TermRef{}, termRefL.Ontology.Set(ontology), termRefL.ID.Set(id))
}

func makeTermCheck(ref TermRef, status string) TermCheck {
	return F.Pipe2(TermCheck{}, termCheckL.Ref.Set(ref), termCheckL.Status.Set(status))
}

// rowTerms lists the ontology terms of r. Blank assay and environment IDs are
// left out.
func rowTerms(r Record) []TermRef {
	return F.Pipe1(
		A.From(
			makeTermRef(phenotypeOntology, recordL.PhenoID.Get(r)),
			makeTermRef(assayOntology, recordL.AssayID.Get(r)),
			makeTermRef(environmentOntology, recordL.EnvID.Get(r)),
		),
		A.Filter(hasTermID),
	)
}

// toSet adapts variadic mapset.NewSet to a unary []string -> Set[string] step.
//
// fp-go:allow-trivial-delegate mapset.NewSet is variadic and cannot be passed as func([]string) mapset.Set[string]
func toSet(ids []string) mapset.Set[string] {
	return mapset.NewSet(ids...)
}

func emptyStringSet() mapset.Set[string] {
	return mapset.NewSet[string]()
}

func nonNilSet(s mapset.Set[string]) mapset.Set[string] {
	return F.Pipe2(
		s,
		O.FromPredicate(P.IsNonZero[mapset.Set[string]]()),
		O.GetOrElse(emptyStringSet),
	)
}

// recordTermSet returns the non-empty ontology term IDs of r as a set.
func recordTermSet(r Record) mapset.Set[string] {
	return F.Pipe2(
		A.From(
			recordL.PhenoID.Get(r),
			recordL.AssayID.Get(r),
			recordL.EnvID.Get(r),
		),
		A.Filter(S.IsNonEmpty),
		toSet,
	)
}

// rowObsoleteTerms returns the sorted term IDs of r that are in obsolete.
func rowObsoleteTerms(obsolete mapset.Set[string], r Record) []string {
	return F.Pipe3(
		r,
		recordTermSet,
		F.Bind2nd(mapset.Set[string].Intersect, nonNilSet(obsolete)),
		mapset.Sorted[string],
	)
}

func tagRequest(ref TermRef) *annopb.TagRequest {
	id := termRefL.ID.Get(ref)
	req := new(annopb.TagRequest)
	req.Name = toProtoTermID(id)
	req.Ontology = termRefL.Ontology.Get(ref)
	return req
}

func getTermErr(id string, err error) error {
	return fmt.Errorf("get term %s: %w", id, err)
}

// recoverMissingTerm turns a NotFound lookup into a termMissing result. Other
// errors stop the run.
func recoverMissingTerm(ref TermRef, err error) IOE.IOEither[error, TermCheck] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isNotFound,
			P.Fold(
				F.Flow2(
					F.Bind1st(getTermErr, termRefL.ID.Get(ref)),
					IOE.Left[TermCheck, error],
				),
				F.Constant1[error](IOE.Of[error](makeTermCheck(ref, termMissing))),
			),
		),
	)
}

func (s State) checkOneTerm(ref TermRef) IOE.IOEither[error, TermCheck] {
	req := tagRequest(ref)
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](IOE.TryCatchError(func() (*annopb.AnnotationTag, error) {
			return stateL.Anno.Get(s).GetAnnotationTag(stateL.Context.Get(s), req)
		}))),
		IOE.Map[error](F.Flow2(tagStatus, F.Bind1st(makeTermCheck, ref))),
		IOE.OrElse(F.Bind1st(recoverMissingTerm, ref)),
	)
}

// requireKnownTerms fails with errMissingTerms, which lists every term ID that
// the annotation service does not know. Otherwise it returns checks.
func requireKnownTerms(checks []TermCheck) E.Either[error, []TermCheck] {
	return F.Pipe4(
		checks,
		A.Filter(isMissingTerm),
		A.Map(termCheckID.Get),
		E.FromPredicate(
			predarrays.LenEq[string](0),
			F.Bind1st(joinSentinelErr, errMissingTerms),
		),
		E.Map[error](F.Constant1[[]string](checks)),
	)
}

// CheckTerms looks up every unique ontology term of State.Rows in the
// annotation service and returns the set of obsolete term IDs. Unknown terms
// are reported together. Other RPC errors stop at once.
func CheckTerms(s State) IOE.IOEither[error, mapset.Set[string]] {
	return F.Pipe6(
		s,
		stateL.Rows.Get,
		A.Chain(rowTerms),
		A.Uniq(F.Identity[TermRef]),
		traverseSeq(s.checkOneTerm),
		IOE.ChainEitherK(requireKnownTerms),
		IOE.Map[error](F.Flow3(A.Filter(isObsoleteTerm), A.Map(termCheckID.Get), toSet)),
	)
}

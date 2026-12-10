package phenotype

import (
	"fmt"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	EQ "github.com/IBM/fp-go/v2/eq"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	Str "github.com/IBM/fp-go/v2/string"
	T "github.com/IBM/fp-go/v2/tuple"
	arrutils "github.com/dictyBase/fp-go-loom/array"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	"github.com/dictyBase/fp-go-loom/strutils"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type (
	termRef     = T.Tuple2[string, string]
	termEntry   = PR.Pair[string, string]
	termOutcome = E.Either[string, termEntry]
)

var (
	grpcCodeEq      = EQ.FromStrictEquals[codes.Code]()
	isNotFound      = F.Flow2(status.Code, F.Bind1st(grpcCodeEq.Equals, codes.NotFound))
	hasTermID       = F.Flow2(T.Second[string, string], Str.IsNonEmpty)
	leftTermOutcome = F.Flow2(
		E.Swap[string, termEntry],
		E.ToOption[termEntry, string],
	)
	hasStrainIDs = F.Flow2(stateL.StrainIDs.Get, predarrays.IsNonEmpty[string]())
	strainIDsOf  = F.Pipe1(hasStrainIDs, P.Fold(uniqueStrainIDs, stateL.StrainIDs.Get))
)

func uniqueStrainIDs(s State) []string {
	return F.Pipe3(
		s,
		stateL.Rows.Get,
		A.Map(recordL.StrainID.Get),
		A.Uniq(F.Identity[string]),
	)
}

func termKey(ontology, id string) string {
	return strutils.JoinStrings(ontology, keySep, id)
}

func termRefKey(ref termRef) string {
	return termKey(ref.F1, ref.F2)
}

func termDisplay(ref termRef) string {
	return strutils.JoinStrings(ref.F1, " ", ref.F2)
}

func stockIDRequest(id string) *stockpb.StockId {
	req := new(stockpb.StockId)
	req.Id = id
	return req
}

func tagRequest(onto, id string) *annopb.TagRequest {
	req := new(annopb.TagRequest)
	req.Ontology = onto
	req.Name = id
	return req
}

func joinSentinelErr(sentinel error, items []string) error {
	return fmt.Errorf("%w: %s", sentinel, strutils.JoinComma(items))
}

func appendNext[In, Out any](
	step T.Tuple2[IOE.Kleisli[error, In, Out], In],
	xs []Out,
) IOE.IOEither[error, []Out] {
	return F.Pipe1(
		step.F1(step.F2),
		IOE.Map[error](F.Bind1st(A.Append[Out], xs)),
	)
}

func traverseSeq[In, Out any](f IOE.Kleisli[error, In, Out]) IOE.Kleisli[error, []In, []Out] {
	return A.Reduce(
		func(acc IOE.IOEither[error, []Out], item In) IOE.IOEither[error, []Out] {
			return F.Pipe1(
				acc,
				IOE.Chain(F.Bind1st(appendNext[In, Out], T.MakeTuple2(f, item))),
			)
		},
		IOE.Of[error](A.Empty[Out]()),
	)
}

func getStrainErr(id string, err error) error {
	return fmt.Errorf("get strain %s: %w", id, err)
}

func recoverMissingStrain(id string, err error) IOE.IOEither[error, O.Option[string]] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isNotFound,
			P.Fold(
				F.Flow2(F.Bind1st(getStrainErr, id), IOE.Left[O.Option[string], error]),
				F.Constant1[error](IOE.Of[error](O.Some(id))),
			),
		),
	)
}

func (s State) checkOneStrain(id string) IOE.IOEither[error, O.Option[string]] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](IOE.TryCatchError(func() (*stockpb.Strain, error) {
			return stateL.Stock.Get(s).GetStrain(stateL.Context.Get(s), stockIDRequest(id))
		}))),
		IOE.Map[error](F.Constant1[*stockpb.Strain](O.None[string]())),
		IOE.OrElse(F.Bind1st(recoverMissingStrain, id)),
	)
}

// CheckStrains verifies that every unique strain_id in State.Rows exists in the
// stock service. Missing strains are reported together; other RPC errors stop at once.
func CheckStrains(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		strainIDsOf,
		traverseSeq(s.checkOneStrain),
		IOE.ChainEitherK(F.Flow2(
			arrutils.Compact[string],
			E.FromPredicate(
				predarrays.LenEq[string](0),
				F.Bind1st(joinSentinelErr, errMissingStrains),
			),
		)),
		IOE.Map[error](F.Constant1[[]string](s)),
	)
}

func rowTerms(r Record) []termRef {
	return F.Pipe1(
		[]termRef{
			T.MakeTuple2(ontoPhenotype, recordL.PhenoID.Get(r)),
			T.MakeTuple2(ontoAssay, recordL.AssayID.Get(r)),
			T.MakeTuple2(ontoEnv, recordL.EnvID.Get(r)),
		},
		A.Filter(hasTermID),
	)
}

func resolvedTermEntry(ref termRef, tag *annopb.AnnotationTag) termOutcome {
	return E.Right[string](PR.MakePair(termRefKey(ref), tag.GetName()))
}

func classifyTag(ref termRef, tag *annopb.AnnotationTag) termOutcome {
	return F.Pipe1(
		tag,
		F.Pipe1(
			(*annopb.AnnotationTag).GetIsObsolete,
			P.Fold(
				F.Bind1st(resolvedTermEntry, ref),
				F.Constant1[*annopb.AnnotationTag](E.Left[termEntry](termDisplay(ref))),
			),
		),
	)
}

func getTagErr(ref termRef, err error) error {
	return fmt.Errorf("get tag %s: %w", termDisplay(ref), err)
}

func recoverMissingTerm(ref termRef, err error) IOE.IOEither[error, termOutcome] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isNotFound,
			P.Fold(
				F.Flow2(F.Bind1st(getTagErr, ref), IOE.Left[termOutcome, error]),
				F.Constant1[error](IOE.Of[error](E.Left[termEntry](termDisplay(ref)))),
			),
		),
	)
}

func (s State) resolveOneTerm(ref termRef) IOE.IOEither[error, termOutcome] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](IOE.TryCatchError(func() (*annopb.AnnotationTag, error) {
			return stateL.Anno.Get(s).GetAnnotationTag(
				stateL.Context.Get(s),
				tagRequest(ref.F1, ref.F2),
			)
		}))),
		IOE.Map[error](F.Bind1st(classifyTag, ref)),
		IOE.OrElse(F.Bind1st(recoverMissingTerm, ref)),
	)
}

func badTermsFrom(outcomes []termOutcome) []string {
	return F.Pipe1(outcomes, A.FilterMap(leftTermOutcome))
}

func collectLabels(outcomes []termOutcome) E.Either[error, map[string]string] {
	return F.Pipe3(
		outcomes,
		E.FromPredicate(
			F.Flow2(badTermsFrom, predarrays.LenEq[string](0)),
			F.Flow2(badTermsFrom, F.Bind1st(joinSentinelErr, errBadTerms)),
		),
		E.Map[error](A.FilterMap(E.ToOption[string, termEntry])),
		E.Map[error](R.FromEntries[string, string]),
	)
}

// ResolveTerms fetches every unique non-blank ontology term referenced in
// State.Rows and returns a map of termKey(ontology, id) to tag label.
func ResolveTerms(s State) IOE.IOEither[error, map[string]string] {
	return F.Pipe5(
		s,
		stateL.Rows.Get,
		A.Chain(rowTerms),
		A.Uniq(termRefKey),
		traverseSeq(s.resolveOneTerm),
		IOE.ChainEitherK(collectLabels),
	)
}

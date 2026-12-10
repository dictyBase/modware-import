package phenotype

import (
	"fmt"

	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	N "github.com/IBM/fp-go/v2/number"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	T "github.com/IBM/fp-go/v2/tuple"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"golang.org/x/exp/collection/set"
)

type (
	strainRank     = PR.Pair[string, int64]
	strainSnapshot = T.Tuple2[strainRank, []PhenoKey]
)

var (
	hasNextCursor   = F.Flow2((*annopb.Meta).GetNextCursor, P.IsNonZero[int64]())
	annoPageHasNext = F.Flow2((*annopb.TaggedAnnotationCollection).GetMeta, hasNextCursor)

	annoItemAttrs = (*annopb.TaggedAnnotationCollection_Data).GetAttributes
	annoItemRank  = F.Flow2(annoItemAttrs, (*annopb.TaggedAnnotationAttributes).GetRank)
	annoItemOnto  = F.Flow2(annoItemAttrs, (*annopb.TaggedAnnotationAttributes).GetOntology)
	annoItemTag   = F.Flow2(annoItemAttrs, (*annopb.TaggedAnnotationAttributes).GetTag)
	annoItemActv  = P.Not(
		F.Flow2(annoItemAttrs, (*annopb.TaggedAnnotationAttributes).GetIsObsolete),
	)
	isActivePhenoAnno = F.Pipe1(
		annoItemActv,
		P.And(F.Flow2(annoItemOnto, predord.StrEq(ontoPhenotype))),
	)
)

func makePhenoKey(strainID, phenoTerm string) PhenoKey {
	return F.Pipe2(
		PhenoKey{},
		phenoKeyL.StrainID.Set(strainID),
		phenoKeyL.PhenoTerm.Set(phenoTerm),
	)
}

func annoListRequest(id string, cursor int64) *annopb.ListParameters {
	req := new(annopb.ListParameters)
	req.Filter = fmt.Sprintf("entry_id==%s", id)
	req.Limit = listPageLimit
	req.Cursor = cursor
	return req
}

func listAnnosErr(id string, err error) error {
	return fmt.Errorf("list annotations %s: %w", id, err)
}

func recoverEmptyAnnos(
	id string,
	err error,
) IOE.IOEither[error, []*annopb.TaggedAnnotationCollection_Data] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isNotFound,
			P.Fold(
				F.Flow2(
					F.Bind1st(listAnnosErr, id),
					IOE.Left[[]*annopb.TaggedAnnotationCollection_Data, error],
				),
				F.Constant1[error](
					IOE.Of[error](A.Empty[*annopb.TaggedAnnotationCollection_Data]()),
				),
			),
		),
	)
}

func concatAnnos(
	first, rest []*annopb.TaggedAnnotationCollection_Data,
) []*annopb.TaggedAnnotationCollection_Data {
	return A.ArrayConcatAll(first, rest)
}

func (s State) nextAnnoPage(
	id string,
	resp *annopb.TaggedAnnotationCollection,
) IOE.IOEither[error, []*annopb.TaggedAnnotationCollection_Data] {
	return F.Pipe3(
		resp,
		(*annopb.TaggedAnnotationCollection).GetMeta,
		(*annopb.Meta).GetNextCursor,
		F.Flow2(
			F.Bind1st(s.listAnnos, id),
			IOE.Map[error](F.Bind1st(concatAnnos, resp.GetData())),
		),
	)
}

func (s State) listAnnos(
	id string,
	cursor int64,
) IOE.IOEither[error, []*annopb.TaggedAnnotationCollection_Data] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](IOE.TryCatchError(
			func() (*annopb.TaggedAnnotationCollection, error) {
				return stateL.Anno.Get(s).ListAnnotations(
					stateL.Context.Get(s),
					annoListRequest(id, cursor),
				)
			},
		))),
		IOE.Chain(F.Pipe1(
			annoPageHasNext,
			P.Fold(
				F.Flow2(
					(*annopb.TaggedAnnotationCollection).GetData,
					IOE.Of[error, []*annopb.TaggedAnnotationCollection_Data],
				),
				F.Bind1st(s.nextAnnoPage, id),
			),
		)),
		IOE.OrElse(F.Bind1st(recoverEmptyAnnos, id)),
	)
}

func maxInt64(a, b int64) int64 { return max(a, b) }

func maxRankOpt(acc O.Option[int64], r int64) O.Option[int64] {
	return F.Pipe2(
		acc,
		O.Fold(F.Constant(r), F.Bind1st(maxInt64, r)),
		O.Some[int64],
	)
}

func nextRank(annos []*annopb.TaggedAnnotationCollection_Data) int64 {
	return F.Pipe5(
		annos,
		A.Filter(annoItemActv),
		A.Map(annoItemRank),
		A.Reduce(maxRankOpt, O.None[int64]()),
		O.Map(N.Add[int64](1)),
		O.GetOrElse(F.Constant(int64(0))),
	)
}

func activePhenoKeys(
	id string,
	annos []*annopb.TaggedAnnotationCollection_Data,
) []PhenoKey {
	return F.Pipe3(
		annos,
		A.Filter(isActivePhenoAnno),
		A.Map(annoItemTag),
		A.Map(F.Bind1st(makePhenoKey, id)),
	)
}

func buildStrainSnapshot(
	id string,
	annos []*annopb.TaggedAnnotationCollection_Data,
) strainSnapshot {
	rank := PR.MakePair(id, nextRank(annos))
	keys := activePhenoKeys(id, annos)
	return T.MakeTuple2(rank, keys)
}

func (s State) readExistingStrain(id string) IOE.IOEither[error, strainSnapshot] {
	return F.Pipe2(
		id,
		F.Bind2nd(s.listAnnos, int64(0)),
		IOE.Map[error](F.Bind1st(buildStrainSnapshot, id)),
	)
}

func collectExisting(snaps []strainSnapshot) Existing {
	keys := F.Pipe1(snaps, A.Chain(T.Second[strainRank, []PhenoKey]))
	ranks := F.Pipe2(
		snaps,
		A.Map(T.First[strainRank, []PhenoKey]),
		R.FromEntries[string, int64],
	)
	return F.Pipe2(
		Existing{},
		existingL.Phenos.Set(set.Of(keys...)),
		existingL.NextRanks.Set(ranks),
	)
}

func labelFor(labels map[string]string, onto, id string) string {
	return F.Pipe2(
		labels,
		R.Lookup[string](termKey(onto, id)),
		O.GetOrElse(F.Constant("")),
	)
}

func rowPhenoKey(labels map[string]string, r Record) PhenoKey {
	strainID := recordL.StrainID.Get(r)
	phenoTerm := labelFor(labels, ontoPhenotype, recordL.PhenoID.Get(r))
	return makePhenoKey(strainID, phenoTerm)
}

// ReadExisting reads all annotations for each unique strain_id in State.Rows,
// returning the active (strain_id, phenotype_term) set and per-strain next ranks.
func ReadExisting(s State) IOE.IOEither[error, Existing] {
	return F.Pipe3(
		s,
		strainIDsOf,
		traverseSeq(s.readExistingStrain),
		IOE.Map[error](collectExisting),
	)
}

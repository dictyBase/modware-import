package phenotype

import (
	"fmt"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	N "github.com/IBM/fp-go/v2/number"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/dictyBase/fp-go-loom/strutils"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
)

var (
	hasNextCursor    = F.Flow2((*annopb.Meta).GetNextCursor, P.IsNonZero[int64]())
	groupPageHasNext = F.Flow2((*annopb.TaggedAnnotationGroupCollection).GetMeta, hasNextCursor)
	annoPageHasNext  = F.Flow2((*annopb.TaggedAnnotationCollection).GetMeta, hasNextCursor)

	groupItemAttrs = (*annopb.TaggedAnnotationGroup_Data).GetAttributes
	groupItemRank  = F.Flow2(groupItemAttrs, (*annopb.TaggedAnnotationAttributes).GetRank)
	groupItemOnto  = F.Flow2(groupItemAttrs, (*annopb.TaggedAnnotationAttributes).GetOntology)
	groupItemTag   = F.Flow2(groupItemAttrs, (*annopb.TaggedAnnotationAttributes).GetTag)
	groupItemValue = F.Flow2(groupItemAttrs, (*annopb.TaggedAnnotationAttributes).GetValue)
	groupItemActv  = P.Not(
		F.Flow2(groupItemAttrs, (*annopb.TaggedAnnotationAttributes).GetIsObsolete),
	)

	annoItemAttrs = (*annopb.TaggedAnnotationCollection_Data).GetAttributes
	annoItemRank  = F.Flow2(annoItemAttrs, (*annopb.TaggedAnnotationAttributes).GetRank)
	annoItemActv  = P.Not(
		F.Flow2(annoItemAttrs, (*annopb.TaggedAnnotationAttributes).GetIsObsolete),
	)

	isPubmedItem = F.Pipe1(
		F.Flow2(groupItemOnto, predord.StrEq(ontoDictyAnno)),
		P.And(F.Flow2(groupItemTag, predord.StrEq(tagPubmedID))),
	)
	normalizePMID = F.Flow2(strings.TrimSpace, F.Bind2nd(strings.TrimPrefix, "PMID:"))
)

func groupListRequest(id string, cursor int64) *annopb.ListGroupParameters {
	req := new(annopb.ListGroupParameters)
	req.Filter = fmt.Sprintf("entry_id==%s;ontology==%s", id, ontoPhenotype)
	req.Limit = listPageLimit
	req.Cursor = cursor
	return req
}

func annoListRequest(id string, cursor int64) *annopb.ListParameters {
	req := new(annopb.ListParameters)
	req.Filter = fmt.Sprintf("entry_id==%s", id)
	req.Limit = listPageLimit
	req.Cursor = cursor
	return req
}

func listGroupsErr(id string, err error) error {
	return fmt.Errorf("list annotation groups %s: %w", id, err)
}

func listAnnosErr(id string, err error) error {
	return fmt.Errorf("list annotations %s: %w", id, err)
}

func recoverEmptyGroups(
	id string,
	err error,
) IOE.IOEither[error, []*annopb.TaggedAnnotationGroup] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isNotFound,
			P.Fold(
				F.Flow2(
					F.Bind1st(listGroupsErr, id),
					IOE.Left[[]*annopb.TaggedAnnotationGroup, error],
				),
				F.Constant1[error](IOE.Of[error](A.Empty[*annopb.TaggedAnnotationGroup]())),
			),
		),
	)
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

func pageGroups(resp *annopb.TaggedAnnotationGroupCollection) []*annopb.TaggedAnnotationGroup {
	return F.Pipe2(
		resp,
		(*annopb.TaggedAnnotationGroupCollection).GetData,
		A.Map((*annopb.TaggedAnnotationGroupCollection_Data).GetGroup),
	)
}

func concatGroups(
	first, rest []*annopb.TaggedAnnotationGroup,
) []*annopb.TaggedAnnotationGroup {
	return A.ArrayConcatAll(first, rest)
}

func concatAnnos(
	first, rest []*annopb.TaggedAnnotationCollection_Data,
) []*annopb.TaggedAnnotationCollection_Data {
	return A.ArrayConcatAll(first, rest)
}

func (s State) nextGroupPage(
	id string,
	resp *annopb.TaggedAnnotationGroupCollection,
) IOE.IOEither[error, []*annopb.TaggedAnnotationGroup] {
	return F.Pipe1(
		listGroups(s, id, resp.GetMeta().GetNextCursor()),
		IOE.Map[error](F.Bind1st(concatGroups, pageGroups(resp))),
	)
}

func listGroups(
	s State,
	id string,
	cursor int64,
) IOE.IOEither[error, []*annopb.TaggedAnnotationGroup] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](IOE.TryCatchError(
			func() (*annopb.TaggedAnnotationGroupCollection, error) {
				return stateL.Anno.Get(s).ListAnnotationGroups(
					stateL.Context.Get(s),
					groupListRequest(id, cursor),
				)
			},
		))),
		IOE.Chain(F.Pipe1(
			groupPageHasNext,
			P.Fold(
				F.Flow2(pageGroups, IOE.Of[error, []*annopb.TaggedAnnotationGroup]),
				F.Bind1st(s.nextGroupPage, id),
			),
		)),
		IOE.OrElse(F.Bind1st(recoverEmptyGroups, id)),
	)
}

func (s State) nextAnnoPage(
	id string,
	resp *annopb.TaggedAnnotationCollection,
) IOE.IOEither[error, []*annopb.TaggedAnnotationCollection_Data] {
	return F.Pipe1(
		listAnnos(s, id, resp.GetMeta().GetNextCursor()),
		IOE.Map[error](F.Bind1st(concatAnnos, resp.GetData())),
	)
}

func listAnnos(
	s State,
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

func groupRanks(groups []*annopb.TaggedAnnotationGroup) []int64 {
	return F.Pipe2(
		groups,
		A.Chain((*annopb.TaggedAnnotationGroup).GetData),
		A.Map(groupItemRank),
	)
}

func activeAnnoRanks(annos []*annopb.TaggedAnnotationCollection_Data) []int64 {
	return F.Pipe2(
		annos,
		A.Filter(annoItemActv),
		A.Map(annoItemRank),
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

func nextRank(
	groups []*annopb.TaggedAnnotationGroup,
	annos []*annopb.TaggedAnnotationCollection_Data,
) int64 {
	return F.Pipe3(
		A.ArrayConcatAll(groupRanks(groups), activeAnnoRanks(annos)),
		A.Reduce(maxRankOpt, O.None[int64]()),
		O.Map(N.Add[int64](1)),
		O.GetOrElse(F.Constant(int64(0))),
	)
}

func groupKey(pheno, assay, env, pmid string) string {
	return strutils.JoinStrings(pheno, keySep, assay, keySep, env, keySep, pmid)
}

func firstTagByOntology(items []*annopb.TaggedAnnotationGroup_Data, onto string) string {
	return F.Pipe3(
		items,
		A.FindFirst(F.Flow2(groupItemOnto, predord.StrEq(onto))),
		O.Map(groupItemTag),
		O.GetOrElse(F.Constant("")),
	)
}

func firstPubmedValue(items []*annopb.TaggedAnnotationGroup_Data) string {
	return F.Pipe3(
		items,
		A.FindFirst(isPubmedItem),
		O.Map(F.Flow2(groupItemValue, normalizePMID)),
		O.GetOrElse(F.Constant("")),
	)
}

func activeGroupItems(g *annopb.TaggedAnnotationGroup) []*annopb.TaggedAnnotationGroup_Data {
	return F.Pipe2(g, (*annopb.TaggedAnnotationGroup).GetData, A.Filter(groupItemActv))
}

func existingKey(g *annopb.TaggedAnnotationGroup) string {
	active := activeGroupItems(g)
	return groupKey(
		firstTagByOntology(active, ontoPhenotype),
		firstTagByOntology(active, ontoAssay),
		firstTagByOntology(active, ontoEnv),
		firstPubmedValue(active),
	)
}

func labelFor(labels map[string]string, onto, id string) string {
	return F.Pipe2(
		labels,
		R.Lookup[string](termKey(onto, id)),
		O.GetOrElse(F.Constant("")),
	)
}

func rowKey(labels map[string]string, r Record) string {
	return groupKey(
		labelFor(labels, ontoPhenotype, recordL.PhenoID.Get(r)),
		labelFor(labels, ontoAssay, recordL.AssayID.Get(r)),
		labelFor(labels, ontoEnv, recordL.EnvID.Get(r)),
		normalizePMID(recordL.PMID.Get(r)),
	)
}

func buildExisting(
	groups []*annopb.TaggedAnnotationGroup,
	annos []*annopb.TaggedAnnotationCollection_Data,
) Existing {
	return F.Pipe2(
		Existing{},
		existingL.NextRank.Set(nextRank(groups, annos)),
		existingL.Keys.Set(F.Pipe1(groups, A.Map(existingKey))),
	)
}

func (s State) existingWithGroups(
	id string,
	groups []*annopb.TaggedAnnotationGroup,
) IOE.IOEither[error, PR.Pair[string, Existing]] {
	return F.Pipe2(
		listAnnos(s, id, 0),
		IOE.Map[error](F.Bind1st(buildExisting, groups)),
		IOE.Map[error](F.Bind1st(PR.MakePair[string, Existing], id)),
	)
}

func (s State) readExistingStrain(id string) IOE.IOEither[error, PR.Pair[string, Existing]] {
	return F.Pipe1(
		listGroups(s, id, 0),
		IOE.Chain(F.Bind1st(s.existingWithGroups, id)),
	)
}

// ReadExisting reads all existing phenotype groups and all annotations for
// each unique strain_id in State.Rows, returning per-strain next rank and keys.
func ReadExisting(s State) IOE.IOEither[error, map[string]Existing] {
	return F.Pipe5(
		s,
		stateL.Rows.Get,
		A.Map(recordL.StrainID.Get),
		A.Uniq(F.Identity[string]),
		traverseSeq(s.readExistingStrain),
		IOE.Map[error](R.FromEntries[string, Existing]),
	)
}

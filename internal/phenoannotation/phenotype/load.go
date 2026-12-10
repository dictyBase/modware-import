package phenotype

import (
	"context"
	"errors"
	"fmt"
	"net"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	T "github.com/IBM/fp-go/v2/tuple"
	arrutils "github.com/dictyBase/fp-go-loom/array"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
)

const loadedTemplate = "loaded strain_id={{.Record.StrainID}} rank={{.Rank}} group_id={{.GroupID}}"

type annoSpec = T.Tuple3[string, string, string]

var (
	errUnknownRowWrite = errors.New("unknown row write error")

	isSkippedRow   = F.Flow2(plannedL.Status.Get, predord.StrEq(statusSkipped))
	isCreatedRow   = F.Flow2(plannedL.Status.Get, predord.StrEq(statusCreated))
	hasCreatedRows = F.Flow2(stateL.Plan.Get, A.Any(isCreatedRow))
	needsWriteConn = F.Pipe1(P.Not(stateDryRun.Get), P.And(hasCreatedRows))
	hasAttemptErr  = F.Flow2(rowAttemptL.Err.Get, O.IsSome[error])
	markWouldRow   = F.Pipe1(
		isCreatedRow,
		P.Fold(F.Identity[Planned], plannedL.Status.Set(statusWouldCreate)),
	)
)

func buildAnnotationReq(p Planned, spec annoSpec) *annopb.NewTaggedAnnotation {
	r := plannedL.Record.Get(p)
	attrs := new(annopb.NewTaggedAnnotationAttributes)
	attrs.EntryId = recordL.StrainID.Get(r)
	attrs.Rank = plannedL.Rank.Get(p)
	attrs.CreatedBy = recordL.AssignedBy.Get(r)
	attrs.Ontology = spec.F1
	attrs.Tag = spec.F2
	attrs.Value = spec.F3

	data := new(annopb.NewTaggedAnnotation_Data)
	data.Type = annoResourceType
	data.Attributes = attrs

	req := new(annopb.NewTaggedAnnotation)
	req.Data = data
	return req
}

func optionalSpec(onto, tag, val string, present bool) O.Option[annoSpec] {
	return F.Pipe1(
		present,
		F.Pipe1(
			F.Identity[bool],
			P.Fold(
				F.Constant1[bool](O.None[annoSpec]()),
				F.Constant1[bool](O.Some(T.MakeTuple3(onto, tag, val))),
			),
		),
	)
}

func annotationRequests(p Planned) []*annopb.NewTaggedAnnotation {
	r := plannedL.Record.Get(p)
	assay := recordL.AssayID.Get(r)
	env := recordL.EnvID.Get(r)
	note := recordL.Note.Get(r)
	return F.Pipe2(
		[]O.Option[annoSpec]{
			O.Some(T.MakeTuple3(ontoPhenotype, recordL.PhenoID.Get(r), termNoValue)),
			optionalSpec(ontoAssay, assay, termNoValue, nonblank(assay)),
			optionalSpec(ontoEnv, env, termNoValue, nonblank(env)),
			O.Some(T.MakeTuple3(ontoDictyAnno, tagPubmedID, recordL.PMID.Get(r))),
			optionalSpec(ontoDictyAnno, tagPublicNote, note, nonblank(note)),
		},
		arrutils.Compact[annoSpec],
		A.Map(F.Bind1st(buildAnnotationReq, p)),
	)
}

func groupRequest(ids []string) *annopb.AnnotationIdList {
	req := new(annopb.AnnotationIdList)
	req.Ids = ids
	return req
}

func purgeRequest(id string) *annopb.DeleteAnnotationRequest {
	req := new(annopb.DeleteAnnotationRequest)
	req.Id = id
	req.Purge = true
	return req
}

func failAttempt(att rowAttempt, err error) rowAttempt {
	return F.Pipe1(att, rowAttemptL.Err.Set(O.Some(err)))
}

func appendAttemptID(att rowAttempt, resp *annopb.TaggedAnnotation) rowAttempt {
	return F.Pipe1(
		att,
		rowAttemptL.IDs.Set(A.Append(rowAttemptL.IDs.Get(att), resp.GetData().GetId())),
	)
}

func setAttemptGroupID(att rowAttempt, grp *annopb.TaggedAnnotationGroup) rowAttempt {
	return F.Pipe1(att, rowAttemptL.GroupID.Set(grp.GetGroupId()))
}

func (s State) callCreateAnno(
	req *annopb.NewTaggedAnnotation,
	att rowAttempt,
) IO.IO[rowAttempt] {
	return F.Pipe1(
		IOE.TryCatchError(func() (*annopb.TaggedAnnotation, error) {
			return stateL.Anno.Get(s).CreateAnnotation(stateL.Context.Get(s), req)
		}),
		IOE.Fold(
			F.Flow2(F.Bind1st(failAttempt, att), IO.Of[rowAttempt]),
			F.Flow2(F.Bind1st(appendAttemptID, att), IO.Of[rowAttempt]),
		),
	)
}

func (s State) stepCreateAnno(
	acc IO.IO[rowAttempt],
	req *annopb.NewTaggedAnnotation,
) IO.IO[rowAttempt] {
	return F.Pipe1(
		acc,
		IO.Chain(F.Pipe1(
			hasAttemptErr,
			P.Fold(F.Bind1st(s.callCreateAnno, req), IO.Of[rowAttempt]),
		)),
	)
}

func (s State) callCreateGroup(att rowAttempt) IO.IO[rowAttempt] {
	return F.Pipe1(
		IOE.TryCatchError(func() (*annopb.TaggedAnnotationGroup, error) {
			return stateL.Anno.Get(s).CreateAnnotationGroup(
				stateL.Context.Get(s),
				groupRequest(rowAttemptL.IDs.Get(att)),
			)
		}),
		IOE.Fold(
			F.Flow2(F.Bind1st(failAttempt, att), IO.Of[rowAttempt]),
			F.Flow2(F.Bind1st(setAttemptGroupID, att), IO.Of[rowAttempt]),
		),
	)
}

func (s State) createGroupForAttempt(att rowAttempt) IO.IO[rowAttempt] {
	return F.Pipe1(
		att,
		F.Pipe1(hasAttemptErr, P.Fold(s.callCreateGroup, IO.Of[rowAttempt])),
	)
}

func purgeIDErr(id string, err error) error {
	return fmt.Errorf("purge annotation %s: %w", id, err)
}

func (s State) purgeOneID(id string) IO.IO[O.Option[error]] {
	return F.Pipe1(
		IOE.TryCatchError(func() (*emptypb.Empty, error) {
			return stateL.Anno.Get(s).DeleteAnnotation(
				context.WithoutCancel(stateL.Context.Get(s)),
				purgeRequest(id),
			)
		}),
		IOE.Fold(
			F.Flow3(F.Bind1st(purgeIDErr, id), O.Some[error], IO.Of[O.Option[error]]),
			F.Constant1[*emptypb.Empty](IO.Of(O.None[error]())),
		),
	)
}

func attemptError(att rowAttempt) error {
	return F.Pipe1(
		rowAttemptL.Err.Get(att),
		O.GetOrElse(F.Constant(errUnknownRowWrite)),
	)
}

func loadRowError(ctx T.Tuple2[Planned, error], purgeErrs []error) error {
	r := plannedL.Record.Get(ctx.F1)
	joined := errors.Join(A.ArrayConcatAll([]error{ctx.F2}, purgeErrs)...)
	return fmt.Errorf(
		"load %s rank %d: %w",
		recordL.StrainID.Get(r),
		plannedL.Rank.Get(ctx.F1),
		joined,
	)
}

func (s State) purgeAndFail(p Planned, att rowAttempt) IOE.IOEither[error, Planned] {
	return F.Pipe3(
		rowAttemptL.IDs.Get(att),
		IO.TraverseArraySeq(s.purgeOneID),
		IO.Map(arrutils.Compact[error]),
		IO.Map(F.Flow2(
			F.Bind1st(loadRowError, T.MakeTuple2(p, attemptError(att))),
			E.Left[Planned, error],
		)),
	)
}

func succeedAttempt(p Planned, att rowAttempt) IOE.IOEither[error, Planned] {
	return F.Pipe3(
		p,
		plannedL.GroupID.Set(rowAttemptL.GroupID.Get(att)),
		IO.PrintGo[Planned](loadedTemplate),
		IO.Map(E.Right[error, Planned]),
	)
}

func (s State) createRow(p Planned) IOE.IOEither[error, Planned] {
	return F.Pipe3(
		annotationRequests(p),
		A.Reduce(s.stepCreateAnno, IO.Of(rowAttempt{})),
		IO.Chain(s.createGroupForAttempt),
		IO.Chain(F.Pipe1(
			hasAttemptErr,
			P.Fold(F.Bind1st(succeedAttempt, p), F.Bind1st(s.purgeAndFail, p)),
		)),
	)
}

func (s State) loadActiveRow(p Planned) IOE.IOEither[error, Planned] {
	return F.Pipe1(
		s,
		F.Pipe1(
			stateDryRun.Get,
			P.Fold(
				F.Constant1[State](s.createRow(p)),
				F.Constant1[State](
					IOE.Of[error](F.Pipe1(p, plannedL.Status.Set(statusWouldCreate))),
				),
			),
		),
	)
}

func (s State) loadOneRow(p Planned) IOE.IOEither[error, Planned] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](F.Pipe1(
			p,
			F.Pipe1(isSkippedRow, P.Fold(s.loadActiveRow, IOE.Of[error, Planned])),
		))),
	)
}

// LoadPlan executes State.Plan row by row, passing through skipped rows,
// marking created rows as would-create in dry-run mode, and stopping on cancel
// or the first write error.
func LoadPlan(s State) IOE.IOEither[error, []Planned] {
	return F.Pipe2(
		s,
		stateL.Plan.Get,
		traverseSeq(s.loadOneRow),
	)
}

func dialGRPCError(label string, err error) error {
	return fmt.Errorf("connect %s: %w", label, err)
}

func dialGRPC(service, host, port string) IOE.IOEither[error, *grpc.ClientConn] {
	target := net.JoinHostPort(host, port)
	return F.Pipe1(
		IOE.TryCatchError(func() (*grpc.ClientConn, error) {
			return grpc.NewClient(
				target,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			)
		}),
		IOE.MapLeft[*grpc.ClientConn](
			F.Bind1st(dialGRPCError, fmt.Sprintf("%s gRPC %s", service, target)),
		),
	)
}

func (s State) prepareWithAnnoConn(conn *grpc.ClientConn) IOE.IOEither[error, State] {
	return F.Pipe6(
		s,
		stateL.Anno.Set(annopb.NewTaggedAnnotationServiceClient(conn)),
		IOE.Of[error, State],
		IOE.Let[error](stateL.StrainIDs.Set, uniqueStrainIDs),
		IOE.Chain(CheckStrains),
		IOE.Bind(stateL.Labels.Set, ResolveTerms),
		IOE.Bind(stateL.Existing.Set, ReadExisting),
	)
}

func (s State) prepareWithStockConn(conn *grpc.ClientConn) IOE.IOEither[error, State] {
	return F.Pipe1(
		F.Pipe1(s, stateL.Stock.Set(stockpb.NewStockServiceClient(conn))).prepareWithAnnoConn,
		IOE.WithResource[State](
			dialGRPC("annotation", stateAnnoHost.Get(s), stateAnnoPort.Get(s)),
			IOEF.Close[*grpc.ClientConn],
		),
	)
}

// Prepare opens stock and annotation gRPC connections, checks all strains,
// resolves ontology term labels, reads existing phenotypes and annotations,
// and closes both connections.
func Prepare(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](F.Pipe1(
			s.prepareWithStockConn,
			IOE.WithResource[State](
				dialGRPC("stock", stateStockHost.Get(s), stateStockPort.Get(s)),
				IOEF.Close[*grpc.ClientConn],
			),
		))),
	)
}

// BuildPlanState populates State.Plan from Rows, Labels, and Existing.
func BuildPlanState(s State) State {
	return F.Pipe1(
		s,
		stateL.Plan.Set(BuildPlan(
			stateL.Rows.Get(s),
			stateL.Labels.Get(s),
			stateL.Existing.Get(s),
		)),
	)
}

func dryRunPlan(s State) []Planned {
	return F.Pipe2(s, stateL.Plan.Get, A.Map(markWouldRow))
}

func loadWithoutConn(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		F.Pipe1(stateDryRun.Get, P.Fold(stateL.Plan.Get, dryRunPlan)),
		stateL.Report.Set,
		En.Read(s),
		IOE.Of[error, State],
	)
}

func (s State) loadWithAnnoConn(conn *grpc.ClientConn) IOE.IOEither[error, State] {
	return F.Pipe2(
		s,
		IOE.Of[error, State],
		IOE.Bind(
			stateL.Report.Set,
			F.Constant1[State](LoadPlan(
				F.Pipe1(s, stateL.Anno.Set(annopb.NewTaggedAnnotationServiceClient(conn))),
			)),
		),
	)
}

func loadWithConn(s State) IOE.IOEither[error, State] {
	return F.Pipe1(
		s.loadWithAnnoConn,
		IOE.WithResource[State](
			dialGRPC("annotation", stateAnnoHost.Get(s), stateAnnoPort.Get(s)),
			IOEF.Close[*grpc.ClientConn],
		),
	)
}

// Load writes planned phenotype groups to the annotation service and populates
// State.Report. When --dry-run is set or no row has status created, no gRPC
// connection is opened.
func Load(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(needsWriteConn, P.Fold(loadWithoutConn, loadWithConn))),
	)
}

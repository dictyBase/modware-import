package phenotype

import (
	"fmt"
	"net"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	mapset "github.com/deckarep/golang-set/v3"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/dictyBase/fp-go-loom/strutils"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	loadedTemplate   = "loaded strain_id={{.Record.StrainID}} rank={{.Rank}} group_id={{.GroupID}}"
	obsoleteTemplate = "obsolete strain_id={{.Record.StrainID}} pheno_id={{.Record.PhenoID}} " +
		`terms={{printf "%q" .ObsoleteTerms}}`
)

var (
	isSkippedRow   = F.Flow2(plannedL.Status.Get, predord.StrEq(statusSkipped))
	isCreatedRow   = F.Flow2(plannedL.Status.Get, predord.StrEq(statusCreated))
	needsWriteConn = P.Not(stateDryRun.Get)

	groupItemRank = F.Flow2(
		(*annopb.TaggedAnnotationGroup_Data).GetAttributes,
		(*annopb.TaggedAnnotationAttributes).GetRank,
	)
)

func toProtoTermID(id string) string {
	return strings.ReplaceAll(id, ":", "_")
}

func newPhenotypeRequest(r Record) *annopb.NewPhenotype {
	attrs := new(annopb.NewPhenotypeAttributes)
	attrs.EntryId = recordL.StrainID.Get(r)
	attrs.Phenotype = toProtoTermID(recordL.PhenoID.Get(r))
	attrs.PubmedId = recordL.PMID.Get(r)
	attrs.Environment = toProtoTermID(recordL.EnvID.Get(r))
	attrs.Assay = toProtoTermID(recordL.AssayID.Get(r))
	attrs.Note = recordL.Note.Get(r)
	attrs.CreatedBy = recordL.AssignedBy.Get(r)

	data := new(annopb.NewPhenotype_Data)
	data.Type = phenotypeResourceType
	data.Attributes = attrs

	req := new(annopb.NewPhenotype)
	req.Data = data
	return req
}

func groupRank(grp *annopb.TaggedAnnotationGroup) int64 {
	return F.Pipe4(
		grp,
		(*annopb.TaggedAnnotationGroup).GetData,
		A.Head[*annopb.TaggedAnnotationGroup_Data],
		O.Map(groupItemRank),
		O.GetOrElse(F.Constant(int64(0))),
	)
}

func makePlanned(r Record, rank int64, status, groupID string) Planned {
	return F.Pipe4(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Rank.Set(rank),
		plannedL.Status.Set(status),
		plannedL.GroupID.Set(groupID),
	)
}

// wouldCreate records r as a row that a live run creates.
func wouldCreate(r Record) IOE.IOEither[error, Planned] {
	return F.Pipe3(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Status.Set(statusWouldCreate),
		IOE.Of[error, Planned],
	)
}

func loadRowErr(r Record, err error) error {
	return fmt.Errorf(
		"load %s %s: %w",
		recordL.StrainID.Get(r),
		recordL.PhenoID.Get(r),
		err,
	)
}

// fp-go:allow-struct-literal small skipped Planned record
func recoverExistingPheno(r Record, err error) IOE.IOEither[error, Planned] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isAlreadyExists,
			P.Fold(
				F.Flow2(F.Bind1st(loadRowErr, r), IOE.Left[Planned, error]),
				F.Constant1[error](IOE.Right[error](Planned{
					Record: r,
					Status: statusSkipped,
				})),
			),
		),
	)
}

func recordCreated(r Record, grp *annopb.TaggedAnnotationGroup) IOE.IOEither[error, Planned] {
	return F.Pipe2(
		makePlanned(r, groupRank(grp), statusCreated, grp.GetGroupId()),
		IO.PrintGo[Planned](loadedTemplate),
		IO.Map(E.Right[error, Planned]),
	)
}

// markObsolete records r as skipped because it uses the obsolete terms and
// prints one log line for it.
func markObsolete(r Record, terms []string) IOE.IOEither[error, Planned] {
	obsolete := strutils.JoinSpace(terms)
	return F.Pipe5(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Status.Set(statusObsolete),
		plannedL.ObsoleteTerms.Set(obsolete),
		IO.PrintGo[Planned](obsoleteTemplate),
		IO.Map(E.Right[error, Planned]),
	)
}

// routeRow sends r to markObsolete when it uses an obsolete term of
// State.Obsolete, and to write otherwise.
func (s State) routeRow(
	write IOE.Kleisli[error, Record, Planned],
	r Record,
) IOE.IOEither[error, Planned] {
	return F.Pipe2(
		r,
		F.Bind1st(rowObsoleteTerms, stateL.Obsolete.Get(s)),
		F.Pipe1(
			predarrays.IsNonEmpty[string](),
			P.Fold(F.Flow2(F.Constant1[[]string](r), write), F.Bind1st(markObsolete, r)),
		),
	)
}

func (s State) createPhenotype(r Record) IOE.IOEither[error, Planned] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(
			F.Constant1[State](IOE.TryCatchError(func() (*annopb.TaggedAnnotationGroup, error) {
				return stateL.Anno.Get(s).CreatePhenotype(
					stateL.Context.Get(s),
					newPhenotypeRequest(r),
				)
			})),
		),
		IOE.Chain(F.Bind1st(recordCreated, r)),
		IOE.OrElse(F.Bind1st(recoverExistingPheno, r)),
	)
}

// LoadRows executes CreatePhenotype for each row in State.Rows sequentially,
// marking rows with an obsolete term as obsolete without an RPC, marking
// ALREADY_EXISTS responses as skipped, and stopping on cancel or any other
// RPC error.
func LoadRows(s State) IOE.IOEither[error, []Planned] {
	return F.Pipe2(
		s,
		stateL.Rows.Get,
		traverseSeq(F.Bind1st(s.routeRow, s.createPhenotype)),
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

func (s State) prepareWithStockConn(conn *grpc.ClientConn) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		stateL.Stock.Set(stockpb.NewStockServiceClient(conn)),
		IOE.Of[error, State],
		IOE.Chain(CheckStrains),
	)
}

func (s State) checkTermsWithAnnoConn(
	conn *grpc.ClientConn,
) IOE.IOEither[error, mapset.Set[string]] {
	return F.Pipe2(
		s,
		stateL.Anno.Set(annopb.NewTaggedAnnotationServiceClient(conn)),
		CheckTerms,
	)
}

// Prepare checks that all referenced strains exist in the stock service and
// that all ontology terms exist in the annotation service. It records the
// obsolete terms in State.Obsolete. Each check opens and closes its own
// connection, also in dry-run mode.
func Prepare(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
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
		IOE.Bind(stateL.Obsolete.Set, F.Constant1[State](F.Pipe1(
			s.checkTermsWithAnnoConn,
			IOE.WithResource[mapset.Set[string]](
				dialGRPC("annotation", stateAnnoHost.Get(s), stateAnnoPort.Get(s)),
				IOEF.Close[*grpc.ClientConn],
			),
		))),
	)
}

func dryRunRows(s State) IOE.IOEither[error, []Planned] {
	return F.Pipe2(
		s,
		stateL.Rows.Get,
		traverseSeq(F.Bind1st(s.routeRow, wouldCreate)),
	)
}

func loadDryRun(s State) IOE.IOEither[error, State] {
	return F.Pipe2(
		s,
		IOE.Of[error, State],
		IOE.Bind(stateL.Report.Set, dryRunRows),
	)
}

func (s State) loadWithAnnoConn(conn *grpc.ClientConn) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		stateL.Anno.Set(annopb.NewTaggedAnnotationServiceClient(conn)),
		IOE.Of[error, State],
		IOE.Bind(stateL.Report.Set, LoadRows),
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

// Load writes phenotype groups to the annotation service via CreatePhenotype
// and populates State.Report. When --dry-run is set, no gRPC connection is opened.
func Load(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(needsWriteConn, P.Fold(loadDryRun, loadWithConn))),
	)
}

package phenotype

import (
	"context"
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
	MO "github.com/dictyBase/fp-go-loom/matchopt"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const (
	loadedTemplate   = "loaded strain_id={{.Record.StrainID}} rank={{.Rank}} group_id={{.GroupID}}"
	skippedTemplate  = "skipped strain_id={{.Record.StrainID}} pheno_id={{.Record.PhenoID}}"
	obsoleteTemplate = "obsolete strain_id={{.Record.StrainID}} pheno_id={{.Record.PhenoID}} " +
		`reason={{printf "%q" .Reason}}`
)

var (
	isSkippedRow   = F.Flow2(plannedL.Status.Get, predord.StrEq(statusSkipped))
	isCreatedRow   = F.Flow2(plannedL.Status.Get, predord.StrEq(statusCreated))
	needsWriteConn = P.Not(stateDryRun.Get)

	// Domain error predicates for CreatePhenotype responses. An ontology term
	// is never deleted, only made obsolete, so NOT_FOUND means obsolete term.
	isDuplicatePhenotype = isAlreadyExists
	isObsoleteTerm       = isNotFound

	// selectPhenoErrorHandler dispatches a CreatePhenotype error to its
	// row outcome handler.
	selectPhenoErrorHandler = MO.Match(
		failLoadRow,
		A.From(
			MO.Const(isDuplicatePhenotype, markSkipped),
			MO.Const(isObsoleteTerm, markObsolete),
		),
	)

	groupItemRank = F.Flow2(
		(*annopb.TaggedAnnotationGroup_Data).GetAttributes,
		(*annopb.TaggedAnnotationAttributes).GetRank,
	)
)

func toProtoTermID(id string) string {
	return strings.ReplaceAll(id, ":", "_")
}

// fp-go:allow-struct-literal protobuf request message has no fp-go lenses
func newPhenotypeRequest(r Record) *annopb.NewPhenotype {
	return &annopb.NewPhenotype{
		Data: &annopb.NewPhenotype_Data{
			Type: phenotypeResourceType,
			Attributes: &annopb.NewPhenotypeAttributes{
				EntryId:     recordL.StrainID.Get(r),
				Phenotype:   toProtoTermID(recordL.PhenoID.Get(r)),
				PubmedId:    recordL.PMID.Get(r),
				Environment: toProtoTermID(recordL.EnvID.Get(r)),
				Assay:       toProtoTermID(recordL.AssayID.Get(r)),
				Note:        recordL.Note.Get(r),
				CreatedBy:   recordL.AssignedBy.Get(r),
			},
		},
	}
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

// wouldCreate records r as a row that a live run creates.
func wouldCreate(r Record) Planned {
	return F.Pipe2(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Status.Set(statusWouldCreate),
	)
}

func failLoadRow(r Record, err error) IOE.IOEither[error, Planned] {
	return IOE.Left[Planned](fmt.Errorf(
		"load %s %s: %w",
		recordL.StrainID.Get(r),
		recordL.PhenoID.Get(r),
		err,
	))
}

// markSkipped records r as already present in the annotation service.
func markSkipped(r Record, _ error) IOE.IOEither[error, Planned] {
	return F.Pipe3(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Status.Set(statusSkipped),
		IOE.Of[error, Planned],
	)
}

// markObsolete records r as obsolete-term.
// CreatePhenotype answers NOT_FOUND when a term of r is obsolete, because an
// ontology term is never deleted, only made obsolete.
func markObsolete(r Record, err error) IOE.IOEither[error, Planned] {
	reason := status.Convert(err).Message()
	return F.Pipe4(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Status.Set(statusObsolete),
		plannedL.Reason.Set(reason),
		IOE.Of[error, Planned],
	)
}

// recoverPhenoError maps a CreatePhenotype error to its row outcome.
func recoverPhenoError(r Record, err error) IOE.IOEither[error, Planned] {
	handle := F.Pipe1(err, selectPhenoErrorHandler)
	return handle(r, err)
}

func recordCreated(r Record, grp *annopb.TaggedAnnotationGroup) IOE.IOEither[error, Planned] {
	return F.Pipe5(
		Planned{},
		plannedL.Record.Set(r),
		F.Pipe2(grp, groupRank, plannedL.Rank.Set),
		plannedL.Status.Set(statusCreated),
		F.Pipe2(grp, (*annopb.TaggedAnnotationGroup).GetGroupId, plannedL.GroupID.Set),
		IOE.Of[error, Planned],
	)
}

// CreatePhenotype writes one row using ctx and anno without any output.
func CreatePhenotype(
	ctx context.Context,
	anno annopb.TaggedAnnotationServiceClient,
	r Record,
) IOE.IOEither[error, Planned] {
	return F.Pipe5(
		ctx,
		IOE.Of[error, context.Context],
		IOE.ChainEitherK(E.FromError(context.Context.Err)),
		IOE.Chain(
			F.Constant1[context.Context](
				IOE.TryCatchError(func() (*annopb.TaggedAnnotationGroup, error) {
					return anno.CreatePhenotype(ctx, newPhenotypeRequest(r))
				}),
			),
		),
		IOE.Chain(F.Bind1st(recordCreated, r)),
		IOE.OrElse(F.Bind1st(recoverPhenoError, r)),
	)
}

var logOutcome = F.Pipe1(isCreatedRow, P.Fold(
	F.Pipe1(
		isSkippedRow,
		P.Fold(IO.PrintGo[Planned](obsoleteTemplate), IO.PrintGo[Planned](skippedTemplate)),
	),
	IO.PrintGo[Planned](loadedTemplate),
))

// LoadRows executes CreatePhenotype for each row in State.Rows sequentially,
// marking ALREADY_EXISTS responses as skipped, NOT_FOUND (obsolete term)
// responses as obsolete-term, and stopping on cancel or any other RPC error.
func LoadRows(s State) IOE.IOEither[error, []Planned] {
	bindRow := F.Bind12of3(CreatePhenotype)
	write := bindRow(stateL.Context.Get(s), stateL.Anno.Get(s))
	return F.Pipe2(
		s,
		stateL.Rows.Get,
		TraverseSeq(F.Flow2(write, IOE.TapIOK[error](logOutcome))),
	)
}

func dialGRPCError(label string, err error) error {
	return fmt.Errorf("connect %s: %w", label, err)
}

// DialGRPC opens a service connection on demand.
func DialGRPC(service, host, port string) IOE.IOEither[error, *grpc.ClientConn] {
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

// Prepare opens the stock gRPC connection, checks that all referenced strains
// exist, and closes the connection.
func Prepare(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](F.Pipe1(
			s.prepareWithStockConn,
			IOE.WithResource[State](
				DialGRPC("stock", stateStockHost.Get(s), stateStockPort.Get(s)),
				IOEF.Close[*grpc.ClientConn],
			),
		))),
	)
}

func dryRunRows(s State) []Planned {
	return F.Pipe2(s, stateL.Rows.Get, A.Map(wouldCreate))
}

func loadDryRun(s State) IOE.IOEither[error, State] {
	return F.Pipe2(
		s,
		IOE.Of[error, State],
		IOE.Let[error](stateL.Report.Set, dryRunRows),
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
			DialGRPC("annotation", stateAnnoHost.Get(s), stateAnnoPort.Get(s)),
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

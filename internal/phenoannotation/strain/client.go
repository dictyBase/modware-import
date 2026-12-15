package strain

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"

	A "github.com/IBM/fp-go/v2/array"
	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
)

const strainResourceType = "strain"

var (
	dbsID    = regexp.MustCompile("^DBS[0-9]{7}$")
	phenoL   = phenotype.MakeStateLenses()
	summaryL = phenotype.MakeSummaryLenses()
)

func groupCurator(rows []Record) string {
	return F.Pipe3(
		rows,
		A.Head[Record],
		O.Map(recordL.AssignedBy.Get),
		O.GetOrElse(F.Constant("")),
	)
}

func groupPublications(rows []Record) []string {
	return F.Pipe2(rows, A.Map(recordL.PMID.Get), A.Uniq(F.Identity[string]))
}

func newStrainRequest(opts Options, group PR.Pair[string, []Record]) *pb.NewStrain {
	rows := PR.Tail(group)
	curator := groupCurator(rows)
	attrs := new(pb.NewStrainAttributes)
	attrs.CreatedBy = curator
	attrs.UpdatedBy = curator
	attrs.Depositor = optionsL.Depositor.Get(opts)
	attrs.Label = PR.Head(group)
	attrs.Species = optionsL.Species.Get(opts)
	attrs.Publications = groupPublications(rows)
	attrs.DictyStrainProperty = optionsL.StrainProperty.Get(opts)

	data := new(pb.NewStrain_Data)
	data.Type = strainResourceType
	data.Attributes = attrs

	req := new(pb.NewStrain)
	req.Data = data
	return req
}

func callCreateStrain(
	s State,
	req *pb.NewStrain,
) IOE.IOEither[error, *pb.Strain] {
	return IOE.TryCatchError(func() (*pb.Strain, error) {
		ctx := stateL.Context.Get(s)
		return stateL.Client.Get(s).CreateStrain(ctx, req)
	})
}

func badResponseError(got string) error {
	return fmt.Errorf("%w: got %q", errBadResponse, got)
}

func validateStrainID(resp *pb.Strain) E.Either[error, string] {
	return F.Pipe3(
		resp,
		(*pb.Strain).GetData,
		(*pb.Strain_Data).GetId,
		E.FromPredicate(dbsID.MatchString, badResponseError),
	)
}

func createSpecError(desc string, err error) error {
	return fmt.Errorf("create strain %q: %w", desc, err)
}

func toCreated(desc, id string) Created {
	return F.Pipe2(
		Created{},
		createdL.Descriptor.Set(desc),
		createdL.StrainID.Set(id),
	)
}

func requestStrain(group PR.Pair[string, []Record], s State) IOE.IOEither[error, *pb.Strain] {
	return F.Pipe3(
		s,
		stateL.Options.Get,
		F.Bind2nd(newStrainRequest, group),
		F.Bind1st(callCreateStrain, s),
	)
}

func (s State) createOne(group PR.Pair[string, []Record]) IOE.IOEither[error, Created] {
	desc := PR.Head(group)
	return F.Pipe8(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Bind1st(requestStrain, group)),
		IOE.ChainEitherK(validateStrainID),
		IOE.Map[error](F.Bind1st(toCreated, desc)),
		IOE.MapLeft[Created](F.Bind1st(createSpecError, desc)),
		IOE.TapIOK[error](IO.FromConsumer(s.logCreated)),
		IOE.Bind(createdL.Report.Set, F.Bind1st(s.annotate, group)),
	)
}

func (s State) logger() *slog.Logger {
	return F.Pipe3(
		s,
		stateL.Logger.Get,
		O.FromPredicate(P.IsNonZero[*slog.Logger]()),
		O.GetOrElse(slog.Default),
	)
}

// Keep the ID available if a later annotation fails.
func (s State) logCreated(c Created) {
	s.logger().
		Info("created strain", "strain_id", createdL.StrainID.Get(c),
			"descriptor", createdL.Descriptor.Get(c))
}

func toPhenotypeState(s State) phenotype.State {
	ctx := stateL.Context.Get(s)
	annoSvc := stateL.Anno.Get(s)
	return F.Pipe2(
		phenotype.State{},
		phenoL.Context.Set(ctx),
		phenoL.Anno.Set(annoSvc),
	)
}

func (s State) annotate(
	group PR.Pair[string, []Record],
	c Created,
) IOE.IOEither[error, []phenotype.Planned] {
	phenoState := toPhenotypeState(s)
	return F.Pipe3(
		group,
		PR.Tail[string, []Record],
		A.Map(F.Pipe2(c, createdL.StrainID.Get, recordL.StrainID.Set)),
		phenotype.TraverseSeq(phenoState.CreatePhenotype),
	)
}

// LogSummary reports totals only after every strain has completed.
func LogSummary(s State) IO.IO[State] {
	return F.Pipe8(
		s,
		stateL.Created.Get,
		A.Chain(createdL.Report.Get),
		phenoL.Report.Set,
		En.Read(phenotype.State{}),
		phenotype.Summarize,
		IO.Of[phenotype.Summary],
		IO.ChainConsumer(s.logCounts),
		IO.Map(F.Constant1[IO.Void](s)),
	)
}

func (s State) logCounts(summary phenotype.Summary) {
	s.logger().
		Info(
			"batch complete",
			"strains", F.Pipe2(s, stateL.Created.Get, A.Size[Created]),
			"rows", summaryL.Rows.Get(summary),
			"created", summaryL.Created.Get(summary),
			"skipped", summaryL.Skipped.Get(summary),
			"obsolete", summaryL.Obsolete.Get(summary),
		)
}

// CreateStrains creates each deduplicated strain sequentially.
func CreateStrains(s State) IOE.IOEither[error, []Created] {
	return F.Pipe3(
		s,
		stateL.Groups.Get,
		R.Collect(PR.MakePair[string, []Record]),
		phenotype.TraverseSeq(s.createOne),
	)
}

func toConnInterface(conn *grpc.ClientConn) grpc.ClientConnInterface {
	return conn
}

func stockClient(s State) pb.StockServiceClient {
	return F.Pipe3(
		s,
		stateL.StockConn.Get,
		toConnInterface,
		pb.NewStockServiceClient,
	)
}

func annoClient(s State) anno.TaggedAnnotationServiceClient {
	return F.Pipe3(
		s,
		stateL.AnnoConn.Get,
		toConnInterface,
		anno.NewTaggedAnnotationServiceClient,
	)
}

func connectStock(s State) IOE.IOEither[error, State] {
	host := stateHost.Get(s)
	port := statePort.Get(s)
	dial := phenotype.DialGRPC("stock", host, port)
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.Bind(stateL.StockConn.Set, F.Constant1[State](dial)),
		IOE.Let[error](stateL.Client.Set, stockClient),
	)
}

func joinCloseError(firstErr, secondErr error) error {
	return errors.Join(firstErr, secondErr)
}

func abortConnect(s State, err error) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		Close,
		IOE.MapLeft[State](F.Bind1st(joinCloseError, err)),
		IOE.Chain(F.Constant1[State](IOE.Left[State](err))),
	)
}

func connectAnnotation(s State) IOE.IOEither[error, State] {
	host := stateAnnoHost.Get(s)
	port := stateAnnoPort.Get(s)
	dial := phenotype.DialGRPC("annotation", host, port)
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.Bind(stateL.AnnoConn.Set, F.Constant1[State](dial)),
		IOE.Let[error](stateL.Anno.Set, annoClient),
		IOE.OrElse(F.Bind1st(abortConnect, s)),
	)
}

// Connect opens both the stock and annotation gRPC connections and attaches
// them and their service clients to State.
func Connect(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(connectStock),
		IOE.Chain(connectAnnotation),
	)
}

func closeConn(conn *grpc.ClientConn) IOE.IOEither[error, struct{}] {
	return F.Pipe3(
		conn,
		O.FromPredicate(P.IsNonZero[*grpc.ClientConn]()),
		O.Map(IOEF.Close[*grpc.ClientConn]),
		O.GetOrElse(F.Constant(IOE.Of[error](struct{}{}))),
	)
}

func closeStockConn(s State) IOE.IOEither[error, struct{}] {
	return F.Pipe2(s, stateL.StockConn.Get, closeConn)
}

func closeAnnoConn(s State) IOE.IOEither[error, struct{}] {
	return F.Pipe2(s, stateL.AnnoConn.Get, closeConn)
}

func closeAnnoAfterErr(s State, firstErr error) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		closeAnnoConn,
		IOE.MapLeft[struct{}](F.Bind1st(joinCloseError, firstErr)),
		IOE.Chain(F.Constant1[struct{}](IOE.Left[State](firstErr))),
	)
}

// Close closes any open stock and annotation gRPC connections on State.
func Close(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainFirst(closeStockConn),
		IOE.OrElse(F.Bind1st(closeAnnoAfterErr, s)),
		IOE.ChainFirst(closeAnnoConn),
	)
}

func releaseConnections[A any](s State, _ E.Either[error, A]) IOE.IOEither[error, State] {
	return Close(s)
}

// WithConnections opens both gRPC connections, runs action with the connected
// State, and closes both connections whether action succeeds or fails.
func WithConnections[A any](
	action IOE.Kleisli[error, State, A],
	s State,
) IOE.IOEither[error, A] {
	acquire := Connect(s)
	return IOE.Bracket(acquire, action, releaseConnections[A])
}

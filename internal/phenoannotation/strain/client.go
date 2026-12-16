package strain

import (
	"errors"
	"fmt"
	"log/slog"

	A "github.com/IBM/fp-go/v2/array"
	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	ID "github.com/IBM/fp-go/v2/identity"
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

func groupPublications(rows []Record) []string {
	return F.Pipe2(rows, A.Map(recordL.PMID.Get), A.Uniq(F.Identity[string]))
}

// fp-go:allow-struct-literal protobuf request message has no fp-go lenses
func newStrainRequest(s State, group PR.Pair[string, []Record]) *pb.NewStrain {
	opts := stateL.Options.Get(s)
	rows := PR.Tail(group)
	curator := recordL.AssignedBy.Get(rows[0])
	return &pb.NewStrain{
		Data: &pb.NewStrain_Data{
			Type: strainResourceType,
			Attributes: &pb.NewStrainAttributes{
				CreatedBy:           curator,
				UpdatedBy:           curator,
				Depositor:           optionsL.Depositor.Get(opts),
				Label:               PR.Head(group),
				Species:             optionsL.Species.Get(opts),
				Publications:        groupPublications(rows),
				DictyStrainProperty: optionsL.StrainProperty.Get(opts),
			},
		},
	}
}

func (s State) callCreateStrain(
	req *pb.NewStrain,
) IOE.IOEither[error, string] {
	return F.Pipe1(
		IOE.TryCatchError(func() (*pb.Strain, error) {
			return stateStock.Get(s).CreateStrain(StateContext.Get(s), req)
		}),
		IOE.Map[error](func(resp *pb.Strain) string {
			return resp.GetData().GetId()
		}),
	)
}

func createSpecError(desc string, err error) error {
	return fmt.Errorf("create strain %q: %w", desc, err)
}

func (s State) createOne(
	group PR.Pair[string, []Record],
) IOE.IOEither[error, []*anno.TaggedAnnotationGroup] {
	desc := PR.Head(group)
	return F.Pipe10(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](F.Bind2nd(newStrainRequest, group)),
		IOE.Chain(s.callCreateStrain),
		IOE.BindTo[error](F.Flow2(createdL.StrainID.Set, En.Read(Created{}))),
		IOE.LetTo[error](createdL.Descriptor.Set, desc),
		IOE.MapLeft[Created](F.Bind1st(createSpecError, desc)),
		IOE.ChainFirstConsumer[error](s.logCreated),
		IOE.Map[error](func(c Created) []Record {
			return F.Pipe1(
				PR.Tail(group),
				A.Map(F.Pipe2(c, createdL.StrainID.Get, recordL.StrainID.Set)),
			)
		}),
		IOE.Chain(phenotype.TraverseSeq(s.CreatePhenotype)),
	)
}

func (s State) logger() *slog.Logger {
	return F.Pipe3(
		s,
		StateLogger.Get,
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

func totalStrains(s State) int {
	return F.Pipe2(
		s,
		stateL.Groups.Get,
		R.Size[string, []Record],
	)
}

func totalPhenotypes(s State) int {
	return F.Pipe4(
		s,
		stateL.Groups.Get,
		R.Values[string, []Record],
		A.Flatten[Record],
		A.Size[Record],
	)
}

func (s State) countPlanned() State {
	return F.Pipe2(
		s,
		ID.Let(StateTotalStrains.Set, totalStrains),
		ID.Let(StateTotalPhenotypes.Set, totalPhenotypes),
	)
}

func (s State) recordCreated(results [][]*anno.TaggedAnnotationGroup) State {
	createdStrains := A.Size(results)
	createdPhenos := F.Pipe2(
		results,
		A.Flatten[*anno.TaggedAnnotationGroup],
		A.Size[*anno.TaggedAnnotationGroup],
	)
	return F.Pipe2(
		s,
		StateCreatedStrains.Set(createdStrains),
		StateCreatedPhenotypes.Set(createdPhenos),
	)
}

// CreateStrains creates each deduplicated strain sequentially and records stats.
func CreateStrains(s State) IOE.IOEither[error, State] {
	planned := s.countPlanned()
	return F.Pipe4(
		planned,
		stateL.Groups.Get,
		R.Collect(PR.MakePair[string, []Record]),
		phenotype.TraverseSeq(planned.createOne),
		IOE.Map[error](planned.recordCreated),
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
		IOE.Let[error](stateStock.Set, stockClient),
	)
}

func joinCloseError(firstErr, secondErr error) error {
	return errors.Join(firstErr, secondErr)
}

func (s State) abortConnect(err error) IOE.IOEither[error, State] {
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
		IOE.Let[error](stateAnno.Set, annoClient),
		IOE.OrElse(s.abortConnect),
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

func (s State) closeAnnoAfterErr(firstErr error) IOE.IOEither[error, State] {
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
		IOE.OrElse(s.closeAnnoAfterErr),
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

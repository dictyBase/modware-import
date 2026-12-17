package strain

import (
	"errors"
	"fmt"
	"io"
	"log/slog"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	IO "github.com/IBM/fp-go/v2/io"
	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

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
	curator := recordL.AssignedBy.Get(rows[0]) // groups are non-empty: built by groupByDescriptor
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
		IOE.Map[error](F.Bind2nd(assignStrainID, group)),
		IOE.Chain(phenotype.TraverseSeq(s.CreatePhenotype)),
	)
}

// assignStrainID sets the created strain ID on each row of the group.
func assignStrainID(c Created, group PR.Pair[string, []Record]) []Record {
	return F.Pipe2(
		group,
		PR.Tail[string, []Record],
		A.Map(F.Pipe2(c, createdL.StrainID.Get, recordL.StrainID.Set)),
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

// countPlanned sets the planned strain and phenotype totals on s.
func countPlanned(s State) State {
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

// createGroups creates the strain and the phenotypes of each group sequentially
// and records the created counts on s.
func createGroups(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		stateL.Groups.Get,
		R.Collect(PR.MakePair[string, []Record]),
		phenotype.TraverseSeq(s.createOne),
		IOE.Map[error](s.recordCreated),
	)
}

// CreateStrains counts the planned work, then creates each deduplicated strain
// sequentially and records stats.
func CreateStrains(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](countPlanned),
		IOE.Chain(createGroups),
	)
}

func toConnInterface(conn *grpc.ClientConn) grpc.ClientConnInterface {
	return conn
}

func stockClient(c Connections) pb.StockServiceClient {
	return F.Pipe3(
		c,
		connsL.StockConn.Get,
		toConnInterface,
		pb.NewStockServiceClient,
	)
}

func annoClient(c Connections) anno.TaggedAnnotationServiceClient {
	return F.Pipe3(
		c,
		connsL.AnnoConn.Get,
		toConnInterface,
		anno.NewTaggedAnnotationServiceClient,
	)
}

// WithClients copies the stock and annotation service clients from conns onto s.
func WithClients(conns Connections, s State) State {
	return F.Pipe2(
		s,
		F.Pipe2(conns, connsL.Stock.Get, stateStock.Set),
		F.Pipe2(conns, connsL.Anno.Get, stateAnno.Set),
	)
}

func connectStock(s State) IOE.IOEither[error, Connections] {
	host := stateHost.Get(s)
	port := statePort.Get(s)
	dial := phenotype.DialGRPC("stock", host, port)
	return F.Pipe3(
		Connections{},
		IOE.Of[error, Connections],
		IOE.Bind(connsL.StockConn.Set, F.Constant1[Connections](dial)),
		IOE.Let[error](connsL.Stock.Set, stockClient),
	)
}

func joinCloseError(firstErr, secondErr error) error {
	return errors.Join(firstErr, secondErr)
}

func (c Connections) abortConnect(err error) IOE.IOEither[error, Connections] {
	return F.Pipe3(
		c,
		Close,
		IOE.MapLeft[Connections](F.Bind1st(joinCloseError, err)),
		IOE.Chain(F.Constant1[Connections](IOE.Left[Connections](err))),
	)
}

func connectAnnotation(s State, c Connections) IOE.IOEither[error, Connections] {
	host := stateAnnoHost.Get(s)
	port := stateAnnoPort.Get(s)
	dial := phenotype.DialGRPC("annotation", host, port)
	return F.Pipe4(
		c,
		IOE.Of[error, Connections],
		IOE.Bind(connsL.AnnoConn.Set, F.Constant1[Connections](dial)),
		IOE.Let[error](connsL.Anno.Set, annoClient),
		IOE.OrElse(c.abortConnect),
	)
}

// Connect opens both the stock and annotation gRPC connections and returns them
// with their service clients.
func Connect(s State) IOE.IOEither[error, Connections] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(connectStock),
		IOE.Chain(F.Bind1st(connectAnnotation, s)),
	)
}

// closeIfOpen closes c when it is set and succeeds when it is nil.
func closeIfOpen[C interface {
	comparable
	io.Closer
}](c C) IOE.IOEither[error, struct{}] {
	return F.Pipe3(
		c,
		O.FromPredicate(P.IsNonZero[C]()),
		O.Map(IOEF.Close[C]),
		O.GetOrElse(F.Constant(IOE.Of[error](struct{}{}))),
	)
}

func closeStockConn(c Connections) IOE.IOEither[error, struct{}] {
	return F.Pipe2(c, connsL.StockConn.Get, closeIfOpen)
}

func closeAnnoConn(c Connections) IOE.IOEither[error, struct{}] {
	return F.Pipe2(c, connsL.AnnoConn.Get, closeIfOpen)
}

func (c Connections) closeAnnoAfterErr(firstErr error) IOE.IOEither[error, Connections] {
	return F.Pipe3(
		c,
		closeAnnoConn,
		IOE.MapLeft[struct{}](F.Bind1st(joinCloseError, firstErr)),
		IOE.Chain(F.Constant1[struct{}](IOE.Left[Connections](firstErr))),
	)
}

// Close closes any open stock and annotation gRPC connections.
func Close(c Connections) IOE.IOEither[error, Connections] {
	return F.Pipe4(
		c,
		IOE.Of[error, Connections],
		IOE.ChainFirst(closeStockConn),
		IOE.OrElse(c.closeAnnoAfterErr),
		IOE.ChainFirst(closeAnnoConn),
	)
}

// WithResources copies the service clients, the logger, the object store, and
// the input stream from r onto s.
func WithResources(r Resources, s State) State {
	return F.Pipe4(
		s,
		F.Pipe2(r, resourcesL.Conns.Get, F.Curry2(WithClients)),
		F.Pipe2(r, resourcesL.Logger.Get, StateLogger.Set),
		F.Pipe2(r, resourcesL.Store.Get, StateStore.Set),
		F.Pipe2(r, resourcesL.Input.Get, stateL.Input.Set),
	)
}

func closeInputStream(r Resources) IOE.IOEither[error, struct{}] {
	return F.Pipe2(r, resourcesL.Input.Get, closeIfOpen)
}

func closeConns(r Resources) IOE.IOEither[error, struct{}] {
	return F.Pipe3(
		r,
		resourcesL.Conns.Get,
		Close,
		IOE.Map[error](F.Constant1[Connections](struct{}{})),
	)
}

func closeLogFile(r Resources) IOE.IOEither[error, struct{}] {
	return F.Pipe2(r, resourcesL.LogFile.Get, closeIfOpen)
}

// closeErrorOf runs one close step of r and returns its error, or nil.
func closeErrorOf(
	r Resources,
	closeStep func(Resources) IOE.IOEither[error, struct{}],
) IO.IO[error] {
	return F.Pipe2(
		r,
		closeStep,
		IOE.Fold(IO.Of[error], F.Constant1[struct{}](IO.Of[error](nil))),
	)
}

func joinErrors(errs []error) error {
	return errors.Join(errs...)
}

// CloseResources closes the input stream, the gRPC connections, and the log
// file of r. It runs every close step even when an earlier one fails, and it
// joins the close errors.
func CloseResources(r Resources) IOE.IOEither[error, Resources] {
	return F.Pipe5(
		A.From(closeInputStream, closeConns, closeLogFile),
		IO.TraverseArraySeq(F.Bind1st(closeErrorOf, r)),
		IO.Map(joinErrors),
		IOE.FromIO[error, error],
		IOE.ChainEitherK(E.FromError(F.Identity[error])),
		IOE.Map[error](F.Constant1[error](r)),
	)
}

// Abort closes r after a failed open step and returns err joined with any
// close error.
func (r Resources) Abort(err error) IOE.IOEither[error, Resources] {
	return F.Pipe3(
		r,
		CloseResources,
		IOE.MapLeft[Resources](F.Bind1st(joinCloseError, err)),
		IOE.Chain(F.Constant1[Resources](IOE.Left[Resources](err))),
	)
}

// addStore checks the bucket flags, connects to MinIO in bucket mode, and
// stores the object store in r. When a step fails, it closes r.
func (s State) addStore(r Resources) IOE.IOEither[error, Resources] {
	return F.Pipe3(
		s,
		EnsureStore,
		IOE.Map[error](F.Flow2(resourcesL.Store.Set, En.Read(r))),
		IOE.OrElse(r.Abort),
	)
}

// addConns opens the gRPC connections and stores them in r. When a step
// fails, it closes r.
func (s State) addConns(r Resources) IOE.IOEither[error, Resources] {
	return F.Pipe3(
		s,
		Connect,
		IOE.Map[error](F.Flow2(resourcesL.Conns.Set, En.Read(r))),
		IOE.OrElse(r.Abort),
	)
}

// addInput opens the input stream from a local file or from the object store
// of r, and stores it in r. When the open fails, it closes r.
func (s State) addInput(r Resources) IOE.IOEither[error, Resources] {
	return F.Pipe6(
		r,
		resourcesL.Store.Get,
		StateStore.Set,
		En.Read(s),
		openInputStream,
		IOE.Map[error](F.Flow2(resourcesL.Input.Set, En.Read(r))),
		IOE.OrElse(r.Abort),
	)
}

// OpenResources opens the object store, the gRPC connections, and the input
// stream in that sequence and adds them to r. When one step fails, it closes
// all the resources in r and returns the joined error.
func OpenResources(s State, r Resources) IOE.IOEither[error, Resources] {
	return F.Pipe3(
		r,
		s.addStore,
		IOE.Chain(s.addConns),
		IOE.Chain(s.addInput),
	)
}

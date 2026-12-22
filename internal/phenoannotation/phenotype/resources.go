package phenotype

import (
	"errors"
	"io"
	"os"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
)

func toConnInterface(conn *grpc.ClientConn) grpc.ClientConnInterface {
	return conn
}

func stockClient(c Connections) stockpb.StockServiceClient {
	return F.Pipe3(
		c,
		connsL.StockConn.Get,
		toConnInterface,
		stockpb.NewStockServiceClient,
	)
}

func annoClient(c Connections) annopb.TaggedAnnotationServiceClient {
	return F.Pipe3(
		c,
		connsL.AnnoConn.Get,
		toConnInterface,
		annopb.NewTaggedAnnotationServiceClient,
	)
}

// WithClients copies the stock and annotation service clients from conns onto s.
func WithClients(conns Connections, s State) State {
	return F.Pipe2(
		s,
		F.Pipe2(conns, connsL.Stock.Get, stateL.Stock.Set),
		F.Pipe2(conns, connsL.Anno.Get, stateL.Anno.Set),
	)
}

func connectStock(s State) IOE.IOEither[error, Connections] {
	dial := DialGRPC("stock", stateStockHost.Get(s), stateStockPort.Get(s))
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
	dial := DialGRPC("annotation", stateAnnoHost.Get(s), stateAnnoPort.Get(s))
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

func logFilePath(f *os.File) string {
	return F.Pipe3(
		f,
		O.FromPredicate(P.IsNonZero[*os.File]()),
		O.Map((*os.File).Name),
		O.GetOrElse(F.Constant("")),
	)
}

// WithResources copies the service clients, the logger, the object store, the
// input stream, and the log file path from r onto s.
func WithResources(r Resources, s State) State {
	return F.Pipe5(
		s,
		F.Pipe2(r, resourcesL.Conns.Get, F.Curry2(WithClients)),
		F.Pipe2(r, resourcesL.Logger.Get, stateL.Logger.Set),
		F.Pipe2(r, resourcesL.Store.Get, stateL.Store.Set),
		F.Pipe2(r, resourcesL.Input.Get, stateL.Input.Set),
		F.Pipe3(r, resourcesL.LogFile.Get, logFilePath, stateL.LogFilePath.Set),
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

// addStore checks the bucket flags, connects to S3/MinIO in bucket mode, and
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
		stateL.Store.Set,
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

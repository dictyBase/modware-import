package cli

import (
	"context"
	"errors"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	ioeutils "github.com/dictyBase/fp-go-loom/ioeitherutils"
	cli "github.com/urfave/cli/v3"

	"github.com/dictyBase/modware-import/internal/phenoannotation/strain"
)

const summaryTemplate = "Strains created: {{.Stats.CreatedStrains}} / {{.Stats.TotalStrains}}\n" +
	"Phenotypes created: {{.Stats.CreatedPhenotypes}} / {{.Stats.TotalPhenotypes}}"

type resourcesCtxKey struct{}

var (
	strainStateL   = strain.MakeStateLenses()
	strainOptionsL = strain.MakeOptionsLenses()
	// strainResourcesL focuses on the fields of the Resources that Before opens.
	strainResourcesL = strain.MakeResourcesLenses()

	errMissingResources = errors.New("create-strains resources missing from context")
	grpcFlagNames       = A.From(
		"stock-grpc-host",
		"stock-grpc-port",
		"annotation-grpc-host",
		"annotation-grpc-port",
	)
)

func toStrainOptions(c *cli.Command) strain.Options {
	return F.Pipe1(A.From(
		F.Pipe2("input", c.String, strainOptionsL.Input.Set),
		F.Pipe2("input-source", c.String, strainOptionsL.InputSource.Set),
		F.Pipe2("s3-bucket", c.String, strainOptionsL.S3Bucket.Set),
		F.Pipe2("s3-bucket-path", c.String, strainOptionsL.S3BucketPath.Set),
		F.Pipe2("batch", c.String, strainOptionsL.Batch.Set),
		F.Pipe2("s3-server", c.String, strainOptionsL.S3Server.Set),
		F.Pipe2("s3-server-port", c.String, strainOptionsL.S3ServerPort.Set),
		F.Pipe2("access-key", c.String, strainOptionsL.AccessKey.Set),
		F.Pipe2("secret-key", c.String, strainOptionsL.SecretKey.Set),
		F.Pipe2("stock-grpc-host", c.String, strainOptionsL.StockHost.Set),
		F.Pipe2("stock-grpc-port", c.String, strainOptionsL.StockPort.Set),
		F.Pipe2("annotation-grpc-host", c.String, strainOptionsL.AnnoHost.Set),
		F.Pipe2("annotation-grpc-port", c.String, strainOptionsL.AnnoPort.Set),
		F.Pipe2("depositor", c.String, strainOptionsL.Depositor.Set),
		F.Pipe2("species", c.String, strainOptionsL.Species.Set),
		F.Pipe2("strain-property", c.String, strainOptionsL.StrainProperty.Set),
	), En.Reduce[strain.Options])
}

func logStats(s strain.State) {
	strain.StateLogger.Get(s).Info(
		"create-strains summary",
		"total_strains", strain.StateTotalStrains.Get(s),
		"created_strains", strain.StateCreatedStrains.Get(s),
		"total_phenotypes", strain.StateTotalPhenotypes.Get(s),
		"created_phenotypes", strain.StateCreatedPhenotypes.Get(s),
	)
}

func withResources(ctx context.Context, r strain.Resources) context.Context {
	return context.WithValue(ctx, resourcesCtxKey{}, r)
}

func resourcesValue(ctx context.Context) any {
	return ctx.Value(resourcesCtxKey{})
}

func resourcesFromContext(ctx context.Context) O.Option[strain.Resources] {
	return F.Pipe2(ctx, resourcesValue, O.InstanceOf[strain.Resources])
}

func hasGRPCFlags(c *cli.Command) bool {
	return F.Pipe3(
		grpcFlagNames,
		A.Map(c.String),
		A.Filter(P.Not(nonblank)),
		A.IsEmpty[string],
	)
}

func beforeErr(ctx context.Context, err error) PR.Pair[context.Context, error] {
	return PR.MakePair(ctx, err)
}

func beforeOK(ctx context.Context) PR.Pair[context.Context, error] {
	return PR.MakePair(ctx, error(nil))
}

func connectCommand(ctx context.Context, c *cli.Command) IOE.IOEither[error, strain.Connections] {
	return F.Pipe4(
		strain.State{},
		IOE.Of[error, strain.State],
		IOE.LetTo[error](strain.StateContext.Set, ctx),
		IOE.LetTo[error](strainStateL.Options.Set, toStrainOptions(c)),
		IOE.Chain(strain.Connect),
	)
}

// addConnections runs connect and stores its connections in r. When connect
// fails, it closes r and joins the close error.
func addConnections(
	connect IOE.IOEither[error, strain.Connections],
	r strain.Resources,
) IOE.IOEither[error, strain.Resources] {
	return F.Pipe2(
		connect,
		IOE.Map[error](F.Flow2(strainResourcesL.Conns.Set, En.Read(r))),
		IOE.OrElse(r.Abort),
	)
}

// openResources opens the logger and then the gRPC connections, and attaches
// them to ctx as one Resources value.
func openResources(ctx context.Context, c *cli.Command) IOE.IOEither[error, context.Context] {
	return F.Pipe3(
		c,
		setupLogger,
		IOE.Chain(F.Bind1st(addConnections, connectCommand(ctx, c))),
		IOE.Map[error](F.Bind1st(withResources, ctx)),
	)
}

// BeforeCreateStrains opens the logger and the stock and annotation gRPC
// connections and attaches them to the command context as one Resources value.
// When any gRPC host or port flag is blank, it opens nothing so cli/v3 can
// report missing required flags.
func BeforeCreateStrains(ctx context.Context, c *cli.Command) (context.Context, error) {
	res := F.Pipe3(
		c,
		F.Pipe1(
			hasGRPCFlags,
			P.Fold(
				F.Constant1[*cli.Command](IOE.Of[error](ctx)),
				F.Bind1st(openResources, ctx),
			),
		),
		ioeutils.ToEither[error, context.Context],
		E.Fold(F.Bind1st(beforeErr, ctx), beforeOK),
	)
	return PR.Head(res), PR.Tail(res)
}

// AfterCreateStrains closes the gRPC connections and the log file attached to
// the command context and joins the close errors.
func AfterCreateStrains(ctx context.Context, _ *cli.Command) error {
	return F.Pipe4(
		ctx,
		resourcesFromContext,
		O.Fold(
			F.Constant(IOE.Of[error](strain.Resources{})),
			strain.CloseResources,
		),
		ioeutils.ToEither[error, strain.Resources],
		E.ToError[strain.Resources],
	)
}

func attachResources(s strain.State) E.Either[error, strain.State] {
	return F.Pipe4(
		s,
		strain.StateContext.Get,
		resourcesFromContext,
		E.FromOption[strain.Resources](F.Constant(errMissingResources)),
		E.Map[error](F.Bind2nd(strain.WithResources, s)),
	)
}

// RunCreateStrains validates the batch before it creates strains and annotations.
func RunCreateStrains(ctx context.Context, c *cli.Command) error {
	return F.Pipe11(
		strain.State{},
		IOE.Of[error, strain.State],
		IOE.LetTo[error](strain.StateContext.Set, ctx),
		IOE.LetTo[error](strainStateL.Options.Set, toStrainOptions(c)),
		IOE.ChainEitherK(attachResources),
		IOE.Bind(strain.StateStore.Set, strain.EnsureStore),
		IOE.Bind(strainStateL.Groups.Set, strain.ReadInput),
		IOE.Chain(strain.CreateStrains),
		IOE.ChainFirstConsumer[error](logStats),
		IOE.ChainFirstIOK[error](IO.PrintGo[strain.State](summaryTemplate)),
		ioeutils.ToEither[error, strain.State],
		E.ToError[strain.State],
	)
}

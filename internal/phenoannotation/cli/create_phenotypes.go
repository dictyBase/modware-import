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

	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

const phenotypeSummaryTemplate = "Phenotypes created: {{.Stats.CreatedPhenotypes}} / {{.Stats.TotalPhenotypes}}\n" +
	"Phenotypes skipped: {{.Stats.SkippedPhenotypes}}"

type phenotypeResourcesCtxKey struct{}

var (
	phenotypeStateL   = phenotype.MakeStateLenses()
	phenotypeOptionsL = phenotype.MakeOptionsLenses()

	errMissingPhenotypeResources = errors.New("create-phenotypes resources missing from context")
)

func toPhenotypeOptions(c *cli.Command) phenotype.Options {
	return F.Pipe1(A.From(
		F.Pipe2("input", c.String, phenotypeOptionsL.Input.Set),
		F.Pipe2("input-source", c.String, phenotypeOptionsL.InputSource.Set),
		F.Pipe2("s3-bucket", c.String, phenotypeOptionsL.S3Bucket.Set),
		F.Pipe2("s3-bucket-path", c.String, phenotypeOptionsL.S3BucketPath.Set),
		F.Pipe2("batch", c.String, phenotypeOptionsL.Batch.Set),
		phenotypeOptionsL.Command.Set(c.Name),
		F.Pipe2("log-file-bucket-path", c.String, phenotypeOptionsL.LogBucketPath.Set),
		F.Pipe2("s3-server", c.String, phenotypeOptionsL.S3Server.Set),
		F.Pipe2("s3-server-port", c.String, phenotypeOptionsL.S3ServerPort.Set),
		F.Pipe2("access-key", c.String, phenotypeOptionsL.AccessKey.Set),
		F.Pipe2("secret-key", c.String, phenotypeOptionsL.SecretKey.Set),
		F.Pipe2("stock-grpc-host", c.String, phenotypeOptionsL.StockHost.Set),
		F.Pipe2("stock-grpc-port", c.String, phenotypeOptionsL.StockPort.Set),
		F.Pipe2("annotation-grpc-host", c.String, phenotypeOptionsL.AnnoHost.Set),
		F.Pipe2("annotation-grpc-port", c.String, phenotypeOptionsL.AnnoPort.Set),
	), En.Reduce[phenotype.Options])
}

func withPhenotypeResources(ctx context.Context, r phenotype.Resources) context.Context {
	return context.WithValue(ctx, phenotypeResourcesCtxKey{}, r)
}

func phenotypeResourcesValue(ctx context.Context) any {
	return ctx.Value(phenotypeResourcesCtxKey{})
}

func phenotypeResourcesFromContext(ctx context.Context) O.Option[phenotype.Resources] {
	return F.Pipe2(ctx, phenotypeResourcesValue, O.InstanceOf[phenotype.Resources])
}

// openPhenotypeResources opens the logger, the object store, the gRPC
// connections, and the input stream, and attaches them to ctx as one Resources
// value.
func openPhenotypeResources(
	ctx context.Context,
	c *cli.Command,
) IOE.IOEither[error, context.Context] {
	return F.Pipe4(
		c,
		setupLogger,
		IOE.Map[error](phenotypeResources),
		IOE.Chain(F.Pipe2(
			c,
			F.Bind1st(phenotypeCommandState, ctx),
			F.Curry2(phenotype.OpenResources),
		)),
		IOE.Map[error](F.Bind1st(withPhenotypeResources, ctx)),
	)
}

// BeforeCreatePhenotypes opens the logger, the object store in bucket mode, the
// stock and annotation gRPC connections, and the input stream. It attaches them
// to the command context as one Resources value.
// When any gRPC host or port flag is blank, it opens nothing so cli/v3 can
// report missing required flags.
func BeforeCreatePhenotypes(ctx context.Context, c *cli.Command) (context.Context, error) {
	res := F.Pipe3(
		c,
		F.Pipe1(
			hasGRPCFlags,
			P.Fold(
				F.Constant1[*cli.Command](IOE.Of[error](ctx)),
				F.Bind1st(openPhenotypeResources, ctx),
			),
		),
		ioeutils.ToEither[error, context.Context],
		E.Fold(F.Bind1st(beforeErr, ctx), beforeOK),
	)
	return PR.Head(res), PR.Tail(res)
}

// AfterCreatePhenotypes closes the input stream, the gRPC connections, and the
// log file attached to the command context and joins the close errors.
func AfterCreatePhenotypes(ctx context.Context, _ *cli.Command) error {
	return F.Pipe4(
		ctx,
		phenotypeResourcesFromContext,
		O.Fold(
			F.Constant(IOE.Of[error](phenotype.Resources{})),
			phenotype.CloseResources,
		),
		ioeutils.ToEither[error, phenotype.Resources],
		E.ToError[phenotype.Resources],
	)
}

func attachPhenotypeResources(s phenotype.State) E.Either[error, phenotype.State] {
	return F.Pipe4(
		s,
		phenotypeStateL.Context.Get,
		phenotypeResourcesFromContext,
		E.FromOption[phenotype.Resources](F.Constant(errMissingPhenotypeResources)),
		E.Map[error](F.Bind2nd(phenotype.WithResources, s)),
	)
}

// RunCreatePhenotypes validates every row of the input CSV, checks that each
// strain exists, and then creates the phenotypes one by one.
func RunCreatePhenotypes(ctx context.Context, c *cli.Command) error {
	return F.Pipe12(
		phenotype.State{},
		IOE.Of[error, phenotype.State],
		IOE.LetTo[error](phenotypeStateL.Context.Set, ctx),
		IOE.LetTo[error](phenotypeStateL.Options.Set, toPhenotypeOptions(c)),
		IOE.ChainEitherK(attachPhenotypeResources),
		IOE.Bind(phenotypeStateL.Rows.Set, phenotype.ReadInput),
		IOE.Chain(phenotype.CheckStrains),
		IOE.Chain(phenotype.Load),
		IOE.ChainFirstConsumer[error](phenotype.State.LogStats),
		IOE.ChainFirstIOK[error](IO.PrintGo[phenotype.State](phenotypeSummaryTemplate)),
		IOE.ChainFirst(phenotype.State.UploadLog),
		ioeutils.ToEither[error, phenotype.State],
		E.ToError[phenotype.State],
	)
}

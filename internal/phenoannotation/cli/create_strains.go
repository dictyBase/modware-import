package cli

import (
	"context"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	ioeutils "github.com/dictyBase/fp-go-loom/ioeitherutils"
	cli "github.com/urfave/cli/v3"

	"github.com/dictyBase/modware-import/internal/phenoannotation/strain"
)

const summaryTemplate = "Strains created: {{.Stats.CreatedStrains}} / {{.Stats.TotalStrains}}\n" +
	"Phenotypes created: {{.Stats.CreatedPhenotypes}} / {{.Stats.TotalPhenotypes}}"

var (
	strainStateL   = strain.MakeStateLenses()
	strainOptionsL = strain.MakeOptionsLenses()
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

// RunCreateStrains validates the batch before it creates strains and annotations.
func RunCreateStrains(ctx context.Context, c *cli.Command) error {
	return F.Pipe11(
		strain.State{},
		IOE.Of[error, strain.State],
		IOE.LetTo[error](strain.StateContext.Set, ctx),
		IOE.LetTo[error](strainStateL.Options.Set, toStrainOptions(c)),
		IOE.Bind(
			strain.StateLogger.Set,
			F.Constant1[strain.State](setupLogger(c)),
		),
		IOE.Bind(strain.StateStore.Set, strain.EnsureStore),
		IOE.Bind(strainStateL.Groups.Set, strain.ReadInput),
		IOE.Chain(
			F.Bind1st(
				strain.WithConnections[strain.State],
				strain.CreateStrains,
			),
		),
		IOE.ChainFirstConsumer[error](logStats),
		IOE.ChainFirstIOK[error](IO.PrintGo[strain.State](summaryTemplate)),
		ioeutils.ToEither[error, strain.State],
		E.ToError[strain.State],
	)
}

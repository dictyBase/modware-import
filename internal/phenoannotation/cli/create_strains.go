package cli

import (
	"context"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	ioeutils "github.com/dictyBase/fp-go-loom/ioeitherutils"
	cli "github.com/urfave/cli/v3"

	"github.com/dictyBase/modware-import/internal/phenoannotation/strain"
)

var (
	strainStateL   = strain.MakeStateLenses()
	strainOptionsL = strain.MakeOptionsLenses()
)

func toStrainOptions(c *cli.Command) strain.Options {
	return En.Reduce([]En.Endomorphism[strain.Options]{
		strainOptionsL.Input.Set(c.String("input")),
		strainOptionsL.Out.Set(c.String("out")),
		strainOptionsL.InputSource.Set(c.String("input-source")),
		strainOptionsL.S3Bucket.Set(c.String("s3-bucket")),
		strainOptionsL.S3BucketPath.Set(c.String("s3-bucket-path")),
		strainOptionsL.Batch.Set(c.String("batch")),
		strainOptionsL.S3OutPath.Set(c.String("s3-out-path")),
		strainOptionsL.S3Server.Set(c.String("s3-server")),
		strainOptionsL.S3ServerPort.Set(c.String("s3-server-port")),
		strainOptionsL.AccessKey.Set(c.String("access-key")),
		strainOptionsL.SecretKey.Set(c.String("secret-key")),
		strainOptionsL.StockHost.Set(c.String("stock-grpc-host")),
		strainOptionsL.StockPort.Set(c.String("stock-grpc-port")),
		strainOptionsL.Depositor.Set(c.String("depositor")),
		strainOptionsL.Species.Set(c.String("species")),
		strainOptionsL.StrainProperty.Set(c.String("strain-property")),
	})
}

// RunCreateStrains is the action of the create-strains subcommand. It
// validates options, initializes S3/MinIO when in bucket mode, refuses to run
// when the batch output object already exists, reads and deduplicates
// new-strain.csv, creates unique strains via stock gRPC, resolves every row,
// publishes the resolved CSV, and prints the summary.
func RunCreateStrains(ctx context.Context, c *cli.Command) error {
	return F.Pipe14(
		strain.State{},
		IOE.Of[error, strain.State],
		IOE.LetTo[error](strainStateL.Context.Set, ctx),
		IOE.LetTo[error](strainStateL.Options.Set, toStrainOptions(c)),
		IOE.ChainEitherK(strain.Valid),
		IOE.Chain(strain.EnsureStore),
		IOE.Chain(strain.RejectExistingOut),
		IOE.Bind(strainStateL.Rows.Set, strain.ReadInput),
		IOE.ChainEitherK(strain.BuildSpecs),
		IOE.Bind(strainStateL.Created.Set, strain.CreateWithDial),
		IOE.ChainEitherK(strain.ResolveRows),
		IOE.Chain(strain.Publish),
		IOE.ChainFirstIOK[error](strain.PrintSummary),
		ioeutils.ToEither[error, strain.State],
		E.ToError[strain.State],
	)
}

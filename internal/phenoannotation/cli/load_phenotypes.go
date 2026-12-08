package cli

import (
	"context"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	ioeutils "github.com/dictyBase/fp-go-loom/ioeitherutils"
	cli "github.com/urfave/cli/v3"

	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

var (
	phenotypeStateL   = phenotype.MakeStateLenses()
	phenotypeOptionsL = phenotype.MakeOptionsLenses()
)

func toPhenotypeOptions(c *cli.Command) phenotype.Options {
	return En.Reduce([]En.Endomorphism[phenotype.Options]{
		phenotypeOptionsL.PhenotypeInput.Set(c.String("phenotype-input")),
		phenotypeOptionsL.CreatedInput.Set(c.String("created-input")),
		phenotypeOptionsL.Out.Set(c.String("out")),
		phenotypeOptionsL.InputSource.Set(c.String("input-source")),
		phenotypeOptionsL.S3Bucket.Set(c.String("s3-bucket")),
		phenotypeOptionsL.S3BucketPath.Set(c.String("s3-bucket-path")),
		phenotypeOptionsL.Batch.Set(c.String("batch")),
		phenotypeOptionsL.S3OutPath.Set(c.String("s3-out-path")),
		phenotypeOptionsL.S3Server.Set(c.String("s3-server")),
		phenotypeOptionsL.S3ServerPort.Set(c.String("s3-server-port")),
		phenotypeOptionsL.AccessKey.Set(c.String("access-key")),
		phenotypeOptionsL.SecretKey.Set(c.String("secret-key")),
		phenotypeOptionsL.StockHost.Set(c.String("stock-grpc-host")),
		phenotypeOptionsL.StockPort.Set(c.String("stock-grpc-port")),
		phenotypeOptionsL.AnnoHost.Set(c.String("annotation-grpc-host")),
		phenotypeOptionsL.AnnoPort.Set(c.String("annotation-grpc-port")),
		phenotypeOptionsL.DryRun.Set(c.Bool("dry-run")),
	})
}

// RunLoadPhenotypes is the action of the load-phenotypes subcommand. It
// validates options, initializes S3/MinIO when in bucket mode, reads and
// validates phenotype.csv and created-strain.csv, checks strains and ontology
// terms, reads existing phenotypes, builds the append-and-skip plan, loads
// phenotype groups (or marks would-create in dry-run mode), publishes the
// report CSV, and prints the summary.
func RunLoadPhenotypes(ctx context.Context, c *cli.Command) error {
	return F.Pipe13(
		phenotype.State{},
		IOE.Of[error, phenotype.State],
		IOE.LetTo[error](phenotypeStateL.Context.Set, ctx),
		IOE.LetTo[error](phenotypeStateL.Options.Set, toPhenotypeOptions(c)),
		IOE.ChainEitherK(phenotype.Valid),
		IOE.Chain(phenotype.EnsureStore),
		IOE.Bind(phenotypeStateL.Rows.Set, phenotype.ReadRows),
		IOE.Chain(phenotype.Prepare),
		IOE.Map[error](phenotype.BuildPlanState),
		IOE.Chain(phenotype.Load),
		IOE.Chain(phenotype.Publish),
		IOE.ChainFirstIOK[error](phenotype.PrintSummary),
		ioeutils.ToEither[error, phenotype.State],
		E.ToError[phenotype.State],
	)
}

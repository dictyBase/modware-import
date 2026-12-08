// Command phenoannotation prepares phenotype annotation batches.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/urfave/cli/v3"

	pheno "github.com/dictyBase/modware-import/internal/phenoannotation/cli"
)

const (
	flagOut      = "out"
	sourceFolder = "folder"
)

func main() { //nolint:funlen
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	app := &cli.Command{
		Name:  "phenoannotation",
		Usage: "Phenotype annotation loading tools",
		Commands: []*cli.Command{
			{
				Name:   "normalize",
				Usage:  "Convert create workbooks into reviewable CSV files",
				Action: pheno.RunNormalize,
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:     sourceFolder,
						Usage:    "Folder of create workbooks",
						Required: true,
					},
					&cli.StringFlag{
						Name:  flagOut,
						Usage: "New output directory",
						Value: "pheno_normalize",
					},
					&cli.StringFlag{
						Name:  "sheet",
						Usage: "Worksheet name (default: first worksheet)",
					},
				},
			},
			{
				Name:   "create-strains",
				Usage:  "Create new strains from normalized new-strain.csv and write resolved CSV",
				Action: pheno.RunCreateStrains,
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:  "input",
						Usage: "Input new-strain CSV path (folder mode) or bare file name (bucket mode)",
						Value: "pheno_normalize/new-strain.csv",
					},
					&cli.StringFlag{
						Name:  flagOut,
						Usage: "Output resolved CSV path (folder mode) or bare file name (bucket mode)",
						Value: "pheno_normalize/created-strain.csv",
					},
					&cli.StringFlag{
						Name:  "input-source",
						Usage: "Storage source for input and output CSV (folder or bucket)",
						Value: sourceFolder,
					},
					&cli.StringFlag{
						Name:  "s3-bucket",
						Usage: "S3 bucket for input and output CSV files",
						Value: "dictybase",
					},
					&cli.StringFlag{
						Name:  "s3-bucket-path",
						Usage: "Input key prefix inside the S3 bucket",
						Value: "import/data/phenoannotation",
					},
					&cli.StringFlag{
						Name:  "batch",
						Usage: "Batch folder name under the input and output prefixes (required in bucket mode)",
					},
					&cli.StringFlag{
						Name:  "s3-out-path",
						Usage: "Output key prefix inside the S3 bucket",
						Value: "export/data/phenoannotation",
					},
					&cli.StringFlag{
						Name:    "s3-server",
						Usage:   "S3 server endpoint",
						Value:   "minio",
						Sources: cli.EnvVars("MINIO_SERVICE_HOST"),
					},
					&cli.StringFlag{
						Name:    "s3-server-port",
						Usage:   "S3 server port",
						Sources: cli.EnvVars("MINIO_SERVICE_PORT"),
					},
					&cli.StringFlag{
						Name:    "access-key",
						Usage:   "S3 access key",
						Sources: cli.EnvVars("user"),
					},
					&cli.StringFlag{
						Name:    "secret-key",
						Usage:   "S3 secret key",
						Sources: cli.EnvVars("pass"),
					},
					&cli.StringFlag{
						Name:     "stock-grpc-host",
						Usage:    "gRPC host address for stock service",
						Required: true,
						Sources:  cli.EnvVars("STOCK_API_SERVICE_HOST"),
					},
					&cli.StringFlag{
						Name:     "stock-grpc-port",
						Usage:    "gRPC port for stock service",
						Required: true,
						Sources:  cli.EnvVars("STOCK_API_SERVICE_PORT"),
					},
					&cli.StringFlag{
						Name:  "depositor",
						Usage: "Depositor email for created strains",
						Value: "dictystocks@northwestern.edu",
					},
					&cli.StringFlag{
						Name:  "species",
						Usage: "Species for created strains",
						Value: "Dictyostelium discoideum",
					},
					&cli.StringFlag{
						Name:  "strain-property",
						Usage: "Strain ontology property term (empty uses stock service default)",
					},
				},
			},
			{
				Name:   "load-phenotypes",
				Usage:  "Append phenotypes from phenotype.csv and created-strain.csv to the annotation service",
				Action: pheno.RunLoadPhenotypes,
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:  "phenotype-input",
						Usage: "Input phenotype CSV path (folder mode) or bare file name (bucket mode)",
						Value: "pheno_normalize/phenotype.csv",
					},
					&cli.StringFlag{
						Name:  "created-input",
						Usage: "Input created-strain CSV path (folder mode) or bare file name (bucket mode); empty skips",
						Value: "pheno_normalize/created-strain.csv",
					},
					&cli.StringFlag{
						Name:  flagOut,
						Usage: "Output report CSV path (folder mode) or bare file name (bucket mode)",
						Value: "pheno_normalize/loaded-phenotype.csv",
					},
					&cli.StringFlag{
						Name:  "input-source",
						Usage: "Storage source for input and output CSV (folder or bucket)",
						Value: sourceFolder,
					},
					&cli.StringFlag{
						Name:  "s3-bucket",
						Usage: "S3 bucket for input and output CSV files",
						Value: "dictybase",
					},
					&cli.StringFlag{
						Name:  "s3-bucket-path",
						Usage: "Input key prefix inside the S3 bucket for phenotype.csv",
						Value: "import/data/phenoannotation",
					},
					&cli.StringFlag{
						Name:  "s3-out-path",
						Usage: "Key prefix inside the S3 bucket for created-strain.csv and report output",
						Value: "export/data/phenoannotation",
					},
					&cli.StringFlag{
						Name:  "batch",
						Usage: "Batch folder name under the input and output prefixes (required in bucket mode)",
					},
					&cli.StringFlag{
						Name:    "s3-server",
						Usage:   "S3 server endpoint",
						Value:   "minio",
						Sources: cli.EnvVars("MINIO_SERVICE_HOST"),
					},
					&cli.StringFlag{
						Name:    "s3-server-port",
						Usage:   "S3 server port",
						Sources: cli.EnvVars("MINIO_SERVICE_PORT"),
					},
					&cli.StringFlag{
						Name:    "access-key",
						Usage:   "S3 access key",
						Sources: cli.EnvVars("user"),
					},
					&cli.StringFlag{
						Name:    "secret-key",
						Usage:   "S3 secret key",
						Sources: cli.EnvVars("pass"),
					},
					&cli.StringFlag{
						Name:     "stock-grpc-host",
						Usage:    "gRPC host address for stock service",
						Required: true,
						Sources:  cli.EnvVars("STOCK_API_SERVICE_HOST"),
					},
					&cli.StringFlag{
						Name:     "stock-grpc-port",
						Usage:    "gRPC port for stock service",
						Required: true,
						Sources:  cli.EnvVars("STOCK_API_SERVICE_PORT"),
					},
					&cli.StringFlag{
						Name:     "annotation-grpc-host",
						Usage:    "gRPC host address for annotation service",
						Required: true,
						Sources:  cli.EnvVars("ANNOTATION_API_SERVICE_HOST"),
					},
					&cli.StringFlag{
						Name:     "annotation-grpc-port",
						Usage:    "gRPC port for annotation service",
						Required: true,
						Sources:  cli.EnvVars("ANNOTATION_API_SERVICE_PORT"),
					},
					&cli.BoolFlag{
						Name:  "dry-run",
						Usage: "Run all checks and write the report without creating annotations",
					},
				},
			},
		},
	}
	err := app.Run(ctx, os.Args)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(pheno.ExitCode(err))
	}
}

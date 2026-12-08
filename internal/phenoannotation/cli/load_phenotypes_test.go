package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cli "github.com/urfave/cli/v3"
)

func TestLoadPhenotypesCancelledRun(t *testing.T) {
	dir := t.TempDir()
	phenoIn := filepath.Join(dir, "phenotype.csv")
	createdIn := filepath.Join(dir, "created-strain.csv")
	out := filepath.Join(dir, "loaded-phenotype.csv")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := &cli.Command{
		Name:   "load-phenotypes",
		Action: RunLoadPhenotypes,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "phenotype-input"},
			&cli.StringFlag{Name: "created-input"},
			&cli.StringFlag{Name: "out"},
			&cli.StringFlag{Name: "input-source", Value: "folder"},
			&cli.StringFlag{Name: "s3-bucket"},
			&cli.StringFlag{Name: "s3-bucket-path"},
			&cli.StringFlag{Name: "batch"},
			&cli.StringFlag{Name: "s3-out-path"},
			&cli.StringFlag{Name: "s3-server"},
			&cli.StringFlag{Name: "s3-server-port"},
			&cli.StringFlag{Name: "access-key"},
			&cli.StringFlag{Name: "secret-key"},
			&cli.StringFlag{Name: "stock-grpc-host"},
			&cli.StringFlag{Name: "stock-grpc-port"},
			&cli.StringFlag{Name: "annotation-grpc-host"},
			&cli.StringFlag{Name: "annotation-grpc-port"},
			&cli.BoolFlag{Name: "dry-run"},
		},
	}
	err := cmd.Run(ctx, []string{
		"load-phenotypes",
		"--phenotype-input", phenoIn,
		"--created-input", createdIn,
		"--out", out,
		"--stock-grpc-host", "127.0.0.1",
		"--stock-grpc-port", "9560",
		"--annotation-grpc-host", "127.0.0.1",
		"--annotation-grpc-port", "9570",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(out); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal(statErr)
	}
}

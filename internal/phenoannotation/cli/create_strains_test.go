package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cli "github.com/urfave/cli/v3"
)

func TestCreateStrainsCancelledRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	out := filepath.Join(dir, "created-strain.csv")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := &cli.Command{
		Name:   "create-strains",
		Action: RunCreateStrains,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "input"},
			&cli.StringFlag{Name: "input-source", Value: "folder"},
			&cli.StringFlag{Name: "s3-bucket"},
			&cli.StringFlag{Name: "s3-bucket-path"},
			&cli.StringFlag{Name: "batch"},
			&cli.StringFlag{Name: "s3-server"},
			&cli.StringFlag{Name: "s3-server-port"},
			&cli.StringFlag{Name: "access-key"},
			&cli.StringFlag{Name: "secret-key"},
			&cli.StringFlag{Name: "annotation-grpc-host", Value: "localhost"},
			&cli.StringFlag{Name: "annotation-grpc-port", Value: "9561"},
			&cli.StringFlag{Name: "stock-grpc-host"},
			&cli.StringFlag{Name: "stock-grpc-port"},
			&cli.StringFlag{Name: "depositor", Value: "dictystocks@northwestern.edu"},
			&cli.StringFlag{Name: "species", Value: "Dictyostelium discoideum"},
			&cli.StringFlag{Name: "strain-property"},
		},
	}
	err := cmd.Run(ctx, []string{
		"create-strains",
		"--input", in,
		"--stock-grpc-host", "127.0.0.1",
		"--stock-grpc-port", "9560",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(out); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal(statErr)
	}
}

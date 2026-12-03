package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	cli "github.com/urfave/cli/v3"
)

func TestCancelledRun(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := &cli.Command{
		Name:   "normalize",
		Action: RunNormalize,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "folder"},
			&cli.StringFlag{Name: "out"},
			&cli.StringFlag{Name: "sheet"},
		},
	}
	err := cmd.Run(ctx, []string{"normalize", "--folder", dir, "--out", out})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestExitCode(t *testing.T) {
	cases := map[error]int{
		nil:                 exitOK,
		io.ErrUnexpectedEOF: exitFailed,
	}
	for err, want := range cases {
		if got := ExitCode(err); got != want {
			t.Fatalf("%v: got %d want %d", err, got, want)
		}
	}
}

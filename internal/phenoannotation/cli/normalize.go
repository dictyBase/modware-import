// Package cli holds the actions of the phenoannotation commands.
package cli

import (
	"context"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	ioeutils "github.com/dictyBase/fp-go-loom/ioeitherutils"
	MO "github.com/dictyBase/fp-go-loom/matchopt"
	cli "github.com/urfave/cli/v3"

	norm "github.com/dictyBase/modware-import/internal/phenoannotation/normalize"
)

// Exit codes of the process.
const (
	exitOK     = 0
	exitFailed = 1
)

var (
	stateL   = norm.MakeStateLenses()
	optionsL = norm.MakeOptionsLenses()

	// ExitCode maps a command error to the process exit code: 0 for no
	// error and 1 otherwise.
	ExitCode = MO.Match(exitFailed, []O.Kleisli[error, int]{
		MO.Const(P.IsZero[error](), exitOK),
	})
)

// toOptions copies the flag values into the options.
func toOptions(c *cli.Command) norm.Options {
	return En.Reduce([]En.Endomorphism[norm.Options]{
		optionsL.Folder.Set(c.String("folder")),
		optionsL.Sheet.Set(c.String("sheet")),
		optionsL.Out.Set(c.String("out")),
	})
}

// RunNormalize is the action of the normalize subcommand. It validates the
// flags, selects files, reads and filters clean rows, publishes the
// batch, and prints the summary. It forces the effect once.
func RunNormalize(ctx context.Context, c *cli.Command) error {
	return F.Pipe10(
		norm.State{},
		IOE.Of[error, norm.State],
		IOE.LetTo[error](stateL.Context.Set, ctx),
		IOE.LetTo[error](stateL.Options.Set, toOptions(c)),
		IOE.ChainEitherK(norm.Valid),
		IOE.Bind(stateL.Files.Set, norm.SelectFiles),
		IOE.Bind(stateL.Batch.Set, norm.ReadFiles),
		IOE.Chain(norm.Publish),
		IOE.ChainFirstIOK[error](norm.PrintSummary),
		ioeutils.ToEither[error, norm.State],
		E.ToError[norm.State],
	)
}

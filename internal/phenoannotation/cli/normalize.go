// Package cli holds the actions of the phenoannotation commands.
package cli

import (
	"context"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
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

const normalizeSummaryTemplate = "files={{len .Files}} existing={{len .Batch.Existing}} new={{len .Batch.New}}"

var (
	stateL   = norm.MakeStateLenses()
	optionsL = norm.MakeOptionsLenses()

	// ExitCode maps a command error to the process exit code: 0 for no
	// error and 1 otherwise.
	ExitCode = MO.Match(exitFailed, A.Of(MO.Const(P.IsZero[error](), exitOK)))
)

// toOptions copies the flag values into the options.
func toOptions(c *cli.Command) norm.Options {
	return F.Pipe1(A.From(
		F.Pipe2("folder", c.String, optionsL.Folder.Set),
		F.Pipe2("sheet", c.String, optionsL.Sheet.Set),
		F.Pipe2("out", c.String, optionsL.Out.Set),
	), En.Reduce[norm.Options])
}

// RunNormalize is the action of the normalize subcommand. It checks the
// options, selects and reads the workbooks, writes the CSV files, and
// prints the summary. It forces the effect once.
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
		IOE.ChainFirstIOK[error](IO.PrintGo[norm.State](normalizeSummaryTemplate)),
		ioeutils.ToEither[error, norm.State],
		E.ToError[norm.State],
	)
}

package cli

import (
	"errors"
	"io"
	"log/slog"
	"os"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	S "github.com/IBM/fp-go/v2/string"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/urfave/cli/v3"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.4 lens --dir . --filename gen_lens.go

// The logger setup in this file serves each phenoannotation subcommand that
// has the --log-level, --log-format, and --log-file flags. It does not depend
// on a domain package. Each subcommand copies the logOutput into its own
// Resources struct.

const (
	logFileMode    os.FileMode = 0o600
	logFileFlag                = os.O_APPEND | os.O_CREATE | os.O_WRONLY
	tempLogPattern             = "phenoannotation-*.log"
)

var (
	stderr io.Writer = os.Stderr
	// openFileAt binds the flag and mode arguments of os.OpenFile (rule 11).
	openFileAt = F.Pipe1(IOE.Eitherize3(os.OpenFile), F.Bind23of3)
	createTemp = IOE.Eitherize2(os.CreateTemp)
	logOutputL = MakelogOutputLenses()
)

// logOutput holds the logger of one run and its log file.
// LogFile is nil when the run logs only to stderr.
// fp-go:Lens
type logOutput struct {
	Logger  *slog.Logger
	LogFile *os.File
}

type logConfig struct {
	command *cli.Command
}

func (cfg logConfig) logger(writer io.Writer) *slog.Logger {
	var opts slog.HandlerOptions
	opts.Level = F.Pipe2(
		levels,
		F.Pipe2("log-level", cfg.command.String, R.Lookup[slog.Level, string]),
		O.GetOrElse(F.Constant(slog.LevelInfo)),
	)
	handler := F.Pipe2(
		"log-format",
		cfg.command.String,
		F.Pipe1(
			predord.StrEq("text"),
			P.Fold(F.Constant1[string](jsonHandler), F.Constant1[string](textHandler)),
		),
	)
	return F.Pipe1(handler(writer, &opts), slog.New)
}

func jsonHandler(w io.Writer, opts *slog.HandlerOptions) slog.Handler {
	return slog.NewJSONHandler(w, opts)
}

func textHandler(w io.Writer, opts *slog.HandlerOptions) slog.Handler {
	return slog.NewTextHandler(w, opts)
}

func teeLog(file *os.File) io.Writer { return io.MultiWriter(os.Stderr, file) }

// A log file must not append JSON or text to the source CSV.
func (cfg logConfig) checkLogTarget(file *os.File) IOE.IOEither[error, os.FileInfo] {
	return F.Pipe2("input-source", cfg.command.String, F.Pipe1(
		predord.StrEq("folder"),
		P.Fold(
			F.Constant1[string](IOE.TryCatchError(file.Stat)),
			F.Constant1[string](cfg.distinctFile(file)),
		),
	))
}

func (cfg logConfig) distinctFile(file *os.File) IOE.IOEither[error, os.FileInfo] {
	return F.Pipe3("input", cfg.command.String, IOEF.Stat, IOE.Chain(F.Bind1st(checkAlias, file)))
}

func checkAlias(file *os.File, source os.FileInfo) IOE.IOEither[error, os.FileInfo] {
	return F.Pipe1(
		IOE.TryCatchError(file.Stat),
		IOE.ChainEitherK(
			E.FromPredicate(
				P.Not(F.Bind1st(os.SameFile, source)),
				F.Constant1[os.FileInfo](errors.New("--log-file must differ from --input")),
			),
		),
	)
}

func joinLogCloseError(firstErr, secondErr error) error {
	return errors.Join(firstErr, secondErr)
}

// abort closes the log file of out after a failed setup step and returns err
// joined with any close error.
func (out logOutput) abort(err error) IOE.IOEither[error, logOutput] {
	return F.Pipe4(
		out,
		logOutputL.LogFile.Get,
		IOEF.Close[*os.File],
		IOE.MapLeft[struct{}](F.Bind1st(joinLogCloseError, err)),
		IOE.Chain(F.Constant1[struct{}](IOE.Left[logOutput](err))),
	)
}

// withLogFile checks the log file of out and builds the logger that writes to
// stderr and to that file. When a step fails, it closes the log file.
func (cfg logConfig) withLogFile(out logOutput) IOE.IOEither[error, logOutput] {
	return F.Pipe4(
		out,
		IOE.Of[error, logOutput],
		IOE.ChainFirst(F.Flow2(logOutputL.LogFile.Get, cfg.checkLogTarget)),
		IOE.Let[error](
			logOutputL.Logger.Set,
			F.Flow3(logOutputL.LogFile.Get, teeLog, cfg.logger),
		),
		IOE.OrElse(out.abort),
	)
}

// stderrOutput holds a logger that writes only to stderr.
func (cfg logConfig) stderrOutput() IOE.IOEither[error, logOutput] {
	return F.Pipe4(
		stderr,
		cfg.logger,
		logOutputL.Logger.Set,
		En.Read(logOutput{}),
		IOE.Of[error, logOutput],
	)
}

// fileOutput opens the log file at path for append and builds the logger
// that writes to stderr and to that file.
func (cfg logConfig) fileOutput(path string) IOE.IOEither[error, logOutput] {
	return F.Pipe3(
		path,
		openFileAt(logFileFlag, logFileMode),
		IOE.Map[error](F.Flow2(logOutputL.LogFile.Set, En.Read(logOutput{}))),
		IOE.Chain(cfg.withLogFile),
	)
}

// tempFileOutput creates a temporary log file so bucket runs always have a
// file on disk to upload when the run succeeds.
func (cfg logConfig) tempFileOutput() IOE.IOEither[error, logOutput] {
	return F.Pipe3(
		tempLogPattern,
		F.Bind1st(createTemp, ""),
		IOE.Map[error](F.Flow2(logOutputL.LogFile.Set, En.Read(logOutput{}))),
		IOE.Chain(cfg.withLogFile),
	)
}

// defaultOutput writes only to stderr in folder mode, and opens a temporary
// log file in bucket mode.
func (cfg logConfig) defaultOutput() IOE.IOEither[error, logOutput] {
	return F.Pipe2(
		"input-source",
		cfg.command.String,
		F.Pipe1(
			predord.StrEq("bucket"),
			P.Fold(
				F.Constant1[string](cfg.stderrOutput()),
				F.Constant1[string](cfg.tempFileOutput()),
			),
		),
	)
}

// setupLogger opens the log file of the --log-file flag, checks it, and builds
// the logger from --log-format and --log-level. In bucket mode without
// --log-file, it opens a temporary file so the run can upload the log. The log
// file stays open in the returned logOutput, and the After hook closes it.
func setupLogger(c *cli.Command) IOE.IOEither[error, logOutput] {
	var cfg logConfig
	cfg.command = c
	return F.Pipe2(
		"log-file",
		c.String,
		F.Pipe1(
			S.IsNonEmpty,
			P.Fold(
				F.Constant1[string](cfg.defaultOutput()),
				cfg.fileOutput,
			),
		),
	)
}

package cli

import (
	"errors"
	"io"
	"log/slog"
	"net/mail"
	"os"
	"regexp"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	S "github.com/IBM/fp-go/v2/string"
	eitherparse "github.com/dictyBase/fp-go-loom/either/parse"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/urfave/cli/v3"

	"github.com/dictyBase/modware-import/internal/phenoannotation/strain"
)

const (
	maxPort                 = 65535
	logFileMode os.FileMode = 0o600
	logFileFlag             = os.O_APPEND | os.O_CREATE | os.O_WRONLY
)

var (
	stderr io.Writer = os.Stderr
	// openFileAt binds the flag and mode arguments of os.OpenFile (rule 11).
	openFileAt    = F.Pipe1(IOE.Eitherize3(os.OpenFile), F.Bind23of3)
	nonblank      = F.Flow2(strings.TrimSpace, S.IsNonEmpty)
	validProperty = F.Pipe1(S.IsEmpty, P.Or(nonblank))
	validSource   = F.Pipe1(predord.StrEq("folder"), P.Or(predord.StrEq("bucket")))
	validBatch    = regexp.MustCompile("^[[:alnum:]][[:alnum:]_.-]*$")
	validFormat   = F.Pipe1(predord.StrEq("json"), P.Or(predord.StrEq("text")))
	levels        = F.Pipe1(A.From(
		PR.MakePair("debug", slog.LevelDebug), PR.MakePair("info", slog.LevelInfo),
		PR.MakePair("warn", slog.LevelWarn), PR.MakePair("error", slog.LevelError),
	), R.FromEntries[string, slog.Level])
)

func checkString(value string, pred P.Predicate[string], message string) error {
	return F.Pipe2(
		value,
		E.FromPredicate(pred, F.Constant1[string](errors.New(message))),
		E.ToError[string],
	)
}

// ValidateNonblank rejects empty values even for explicitly set required flags.
func ValidateNonblank(value string) error {
	return checkString(value, nonblank, "value cannot be blank")
}

// ValidateProperty accepts the stock service default or a property name.
func ValidateProperty(value string) error {
	return checkString(value, validProperty, "invalid strain property")
}

// ValidateSource checks the input storage mode.
func ValidateSource(value string) error {
	return checkString(value, validSource, "expected folder or bucket")
}

// ValidateBatch checks a single bucket path segment.
func ValidateBatch(value string) error {
	return checkString(value, validBatch.MatchString, "invalid batch name")
}

// ValidatePort checks the TCP port range.
func ValidatePort(value string) error {
	return F.Pipe3(
		value,
		eitherparse.ParseInt,
		E.Chain(
			E.FromPredicate(
				predord.IntBetweenInclusive(1, maxPort),
				F.Constant1[int](errors.New("expected port 1 to 65535")),
			),
		),
		E.ToError[int],
	)
}

// ValidateDepositor checks the stock depositor address.
func ValidateDepositor(value string) error {
	return F.Pipe2(value, E.Eitherize1(mail.ParseAddress), E.ToError[*mail.Address])
}

// ValidateFormat checks the slog handler name.
func ValidateFormat(value string) error {
	return checkString(value, validFormat, "expected json or text")
}

// ValidateLevel checks the four supported slog levels.
func ValidateLevel(value string) error {
	return F.Pipe3(
		levels,
		R.Lookup[slog.Level](value),
		E.FromOption[slog.Level](F.Constant(errors.New("expected debug, info, warn, or error"))),
		E.ToError[slog.Level],
	)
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

// withLogFile checks the log file of r and builds the logger that writes to
// stderr and to that file. When a step fails, it closes the log file.
func (cfg logConfig) withLogFile(r strain.Resources) IOE.IOEither[error, strain.Resources] {
	return F.Pipe4(
		r,
		IOE.Of[error, strain.Resources],
		IOE.ChainFirst(F.Flow2(strainResourcesL.LogFile.Get, cfg.checkLogTarget)),
		IOE.Let[error](
			strainResourcesL.Logger.Set,
			F.Flow3(strainResourcesL.LogFile.Get, teeLog, cfg.logger),
		),
		IOE.OrElse(r.Abort),
	)
}

// stderrResources holds a logger that writes only to stderr.
func (cfg logConfig) stderrResources() IOE.IOEither[error, strain.Resources] {
	return F.Pipe4(
		stderr,
		cfg.logger,
		strainResourcesL.Logger.Set,
		En.Read(strain.Resources{}),
		IOE.Of[error, strain.Resources],
	)
}

// fileResources opens the log file at path for append and builds the logger
// that writes to stderr and to that file.
func (cfg logConfig) fileResources(path string) IOE.IOEither[error, strain.Resources] {
	return F.Pipe3(
		path,
		openFileAt(logFileFlag, logFileMode),
		IOE.Map[error](F.Flow2(strainResourcesL.LogFile.Set, En.Read(strain.Resources{}))),
		IOE.Chain(cfg.withLogFile),
	)
}

// setupLogger opens the log file of the --log-file flag, checks it, and builds
// the logger from --log-format and --log-level. The log file stays open in the
// returned Resources until the After hook closes it.
func setupLogger(c *cli.Command) IOE.IOEither[error, strain.Resources] {
	var cfg logConfig
	cfg.command = c
	return F.Pipe2(
		"log-file",
		c.String,
		F.Pipe1(
			S.IsNonEmpty,
			P.Fold(
				F.Constant1[string](cfg.stderrResources()),
				cfg.fileResources,
			),
		),
	)
}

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
	En "github.com/IBM/fp-go/v2/endomorphism"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	"github.com/dictyBase/modware-import/internal/phenoannotation/strain"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	S "github.com/IBM/fp-go/v2/string"
	eitherparse "github.com/dictyBase/fp-go-loom/either/parse"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/urfave/cli/v3"
)

const (
	maxPort                 = 65535
	logFileMode os.FileMode = 0o600
)

var (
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
	state   strain.State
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

func (cfg logConfig) execute(writer io.Writer) IOE.IOEither[error, strain.State] {
	return F.Pipe6(
		writer,
		cfg.logger,
		strainStateL.Logger.Set,
		En.Read(cfg.state),
		IOE.Of[error, strain.State],
		IOE.Bind(strainStateL.Created.Set, strain.CreateWithDial),
		IOE.ChainFirstIOK[error](strain.LogSummary),
	)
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

func (cfg logConfig) withFile(file *os.File) IOE.IOEither[error, strain.State] {
	return F.Pipe4(
		file,
		IOE.Of[error, *os.File],
		IOE.ChainFirst(cfg.checkLogTarget),
		IOE.Map[error](teeLog),
		IOE.Chain(cfg.execute),
	)
}

func (cfg logConfig) openFile(path string) IOE.IOEither[error, strain.State] {
	acquire := IOE.TryCatchError(func() (*os.File, error) {
		return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, logFileMode)
	})
	return F.Pipe1(cfg.withFile, IOEF.Write[strain.State](acquire))
}

func createWithLogger(c *cli.Command, s strain.State) IOE.IOEither[error, strain.State] {
	var cfg logConfig
	cfg.command = c
	cfg.state = s
	return F.Pipe2(
		"log-file",
		c.String,
		F.Pipe1(
			S.IsNonEmpty,
			P.Fold(
				F.Constant1[string](cfg.execute(os.Stderr)),
				cfg.openFile,
			),
		),
	)
}

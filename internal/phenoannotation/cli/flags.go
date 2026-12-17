package cli

import (
	"errors"
	"log/slog"
	"regexp"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	S "github.com/IBM/fp-go/v2/string"
	eitherparse "github.com/dictyBase/fp-go-loom/either/parse"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

// The validators in this file check flags that all phenoannotation
// subcommands share. They do not depend on a domain package.

const maxPort = 65535

var (
	nonblank    = F.Flow2(strings.TrimSpace, S.IsNonEmpty)
	validSource = F.Pipe1(predord.StrEq("folder"), P.Or(predord.StrEq("bucket")))
	validBatch  = regexp.MustCompile("^[[:alnum:]][[:alnum:]_.-]*$")
	validFormat = F.Pipe1(predord.StrEq("json"), P.Or(predord.StrEq("text")))
	levels      = F.Pipe1(A.From(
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

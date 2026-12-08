package phenotype

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

var (
	nonblank        = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	hasCreatedInput = F.Flow2(stateCreatedInput.Get, nonblank)

	isFolderSource = F.Flow2(stateInputSource.Get, predord.StrEq(sourceFolder))
	isBucketSource = F.Flow2(stateInputSource.Get, predord.StrEq(sourceBucket))
	validSource    = F.Pipe1(isFolderSource, P.Or(isBucketSource))

	requiredOptions = F.Pipe5(
		F.Flow2(statePhenotypeInput.Get, nonblank),
		P.And(F.Flow2(stateOut.Get, nonblank)),
		P.And(F.Flow2(stateStockHost.Get, nonblank)),
		P.And(F.Flow2(stateStockPort.Get, nonblank)),
		P.And(F.Flow2(stateAnnoHost.Get, nonblank)),
		P.And(F.Flow2(stateAnnoPort.Get, nonblank)),
	)

	requiredS3Options = F.Pipe6(
		F.Flow2(stateS3Bucket.Get, nonblank),
		P.And(F.Flow2(stateS3BucketPath.Get, nonblank)),
		P.And(F.Flow2(stateS3OutPath.Get, nonblank)),
		P.And(F.Flow2(stateS3Server.Get, nonblank)),
		P.And(F.Flow2(stateS3Port.Get, nonblank)),
		P.And(F.Flow2(stateAccessKey.Get, nonblank)),
		P.And(F.Flow2(stateSecretKey.Get, nonblank)),
	)
	validS3IfBucket = F.Pipe1(P.Not(isBucketSource), P.Or(requiredS3Options))

	batchName          = regexp.MustCompile(`^[[:alnum:]][\w.-]*$`)
	validBatchIfBucket = F.Pipe1(
		P.Not(isBucketSource),
		P.Or(F.Flow2(stateBatch.Get, batchName.MatchString)),
	)

	isDotName = F.Pipe1(predord.StrEq("."), P.Or(predord.StrEq("..")))
	bareName  = F.Pipe1(
		F.Flow2(path.Dir, predord.StrEq(".")),
		P.And(P.Not(isDotName)),
	)
	bareCreatedOrBlank = F.Pipe1(
		P.Not(hasCreatedInput),
		P.Or(F.Flow2(stateCreatedInput.Get, bareName)),
	)
	bareNamesIfBucket = F.Pipe1(
		P.Not(isBucketSource),
		P.Or(F.Pipe2(
			F.Flow2(statePhenotypeInput.Get, bareName),
			P.And(bareCreatedOrBlank),
			P.And(F.Flow2(stateOut.Get, bareName)),
		)),
	)

	distinctPaths = F.Pipe1(
		F.Bind1st(differsFromOut, statePhenotypeInput.Get),
		P.And(F.Pipe1(
			P.Not(hasCreatedInput),
			P.Or(F.Bind1st(differsFromOut, stateCreatedInput.Get)),
		)),
	)
)

func sameCleanPath(a, b string) bool {
	return predord.StringEq.Equals(filepath.Clean(a), filepath.Clean(b))
}

func differsFromOut(getInput func(State) string, s State) bool {
	return F.Pipe1(
		stateOut.Get(s),
		P.Not(F.Bind1st(sameCleanPath, getInput(s))),
	)
}

// Valid checks options before any file or network access.
func Valid(s State) E.Either[error, State] {
	return F.Pipe6(
		s,
		E.FromPredicate(requiredOptions, F.Constant1[State](errSpec)),
		E.Chain(E.FromPredicate(validSource, F.Constant1[State](errBadSource))),
		E.Chain(E.FromPredicate(validS3IfBucket, F.Constant1[State](errS3Spec))),
		E.Chain(E.FromPredicate(bareNamesIfBucket, F.Constant1[State](errBucketName))),
		E.Chain(E.FromPredicate(validBatchIfBucket, F.Constant1[State](errBadBatch))),
		E.Chain(E.FromPredicate(distinctPaths, F.Constant1[State](errSamePath))),
	)
}

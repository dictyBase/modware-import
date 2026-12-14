package strain

import (
	"path"
	"regexp"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
)

var (
	isFolderSource = F.Flow2(stateInputSource.Get, predord.StrEq(sourceFolder))
	isBucketSource = F.Flow2(stateInputSource.Get, predord.StrEq(sourceBucket))
	validSource    = F.Pipe1(isFolderSource, P.Or(isBucketSource))
	hasStore       = F.Flow2(stateL.Store.Get, P.IsNonZero[ObjectStore]())
	needsMinio     = F.Pipe1(isBucketSource, P.And(P.Not(hasStore)))

	requiredS3Options = F.Pipe5(
		F.Flow2(stateS3Bucket.Get, nonblank),
		P.And(F.Flow2(stateS3BucketPath.Get, nonblank)),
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
	// bareName holds when the name has no directory part, so that S3 keys are
	// built under --s3-bucket-path and --batch.
	bareName = F.Pipe1(
		F.Flow2(path.Dir, predord.StrEq(".")),
		P.And(P.Not(isDotName)),
	)
	bareNamesIfBucket = F.Pipe1(
		P.Not(isBucketSource),
		P.Or(F.Flow2(stateInput.Get, bareName)),
	)
	requireStore = E.FromPredicate(hasStore, F.Constant1[State](errNoStore))
)

func inputKey(s State) string {
	return path.Join(stateS3BucketPath.Get(s), stateBatch.Get(s), stateInput.Get(s))
}

func attachMinioStore(s State) IOE.IOEither[error, State] {
	return F.Pipe2(
		s,
		IOE.Of[error, State],
		IOE.ApS(
			stateL.Store.Set,
			objstore.Dial(
				stateS3Server.Get(s),
				stateS3Port.Get(s),
				stateAccessKey.Get(s),
				stateSecretKey.Get(s),
			),
		),
	)
}

// EnsureStore initializes the MinIO ObjectStore when --input-source is bucket
// and no store was injected. In folder mode it returns the state unchanged.
func EnsureStore(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(needsMinio, P.Fold(IOE.Of[error, State], attachMinioStore))),
	)
}

func readS3Bytes(s State) IOE.IOEither[error, []byte] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(getS3Object),
	)
}

func getS3Object(s State) IOE.IOEither[error, []byte] {
	bucket := stateS3Bucket.Get(s)
	key := inputKey(s)
	return IOE.TryCatchError(func() ([]byte, error) {
		return stateL.Store.Get(s).GetObject(stateL.Context.Get(s), bucket, key)
	})
}

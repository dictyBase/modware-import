package strain

import (
	"io"
	"path"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
)

var (
	isBucketSource = F.Flow2(stateInputSource.Get, predord.StrEq(sourceBucket))
	hasStore       = F.Flow2(stateL.Store.Get, P.IsNonZero[ObjectStore]())
	needsMinio     = F.Pipe1(isBucketSource, P.And(P.Not(hasStore)))

	requiredS3Options = F.Pipe2(
		F.Flow2(stateS3Port.Get, nonblank),
		P.And(F.Flow2(stateAccessKey.Get, nonblank)),
		P.And(F.Flow2(stateSecretKey.Get, nonblank)),
	)
	hasBatch = F.Flow2(stateBatch.Get, nonblank)

	isDotName = F.Pipe1(predord.StrEq("."), P.Or(predord.StrEq("..")))
	// bareName holds when the name has no directory part, so that S3 keys are
	// built under --s3-bucket-path and --batch.
	bareName = F.Pipe1(
		F.Flow2(path.Dir, predord.StrEq(".")),
		P.And(P.Not(isDotName)),
	)
	hasBareInput = F.Flow2(stateInput.Get, bareName)
	requireStore = E.FromPredicate(hasStore, F.Constant1[State](errNoStore))
)

// Only bucket mode requires credentials, a batch, and a bare input name.
func validateBucket(s State) E.Either[error, State] {
	return F.Pipe3(s,
		E.FromPredicate(requiredS3Options, F.Constant1[State](errS3Spec)),
		E.Chain(E.FromPredicate(hasBatch, F.Constant1[State](errMissingBatch))),
		E.Chain(E.FromPredicate(hasBareInput, F.Constant1[State](errBucketName))),
	)
}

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
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.ChainEitherK(
			F.Pipe1(
				isBucketSource,
				P.Fold(
					E.Of[error, State],
					validateBucket,
				),
			),
		),
		IOE.Chain(F.Pipe1(needsMinio, P.Fold(IOE.Of[error, State], attachMinioStore))),
	)
}

func openS3Reader(s State) IOE.IOEither[error, io.ReadCloser] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(getS3Object),
	)
}

func getS3Object(s State) IOE.IOEither[error, io.ReadCloser] {
	bucket := stateS3Bucket.Get(s)
	key := inputKey(s)
	return IOE.TryCatchError(func() (io.ReadCloser, error) {
		return stateL.Store.Get(s).OpenObject(stateL.Context.Get(s), bucket, key)
	})
}

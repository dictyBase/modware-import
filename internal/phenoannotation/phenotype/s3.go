package phenotype

import (
	"fmt"
	"io"
	"path"
	"strings"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"

	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
)

var (
	nonblank   = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	hasStore   = F.Flow2(stateL.Store.Get, P.IsNonZero[ObjectStore]())
	needsMinio = F.Pipe1(isBucket, P.And(P.Not(hasStore)))

	requiredS3Options = F.Pipe2(
		F.Flow2(stateS3Port.Get, nonblank),
		P.And(F.Flow2(stateAccessKey.Get, nonblank)),
		P.And(F.Flow2(stateSecretKey.Get, nonblank)),
	)
	hasBatch = F.Flow2(stateBatch.Get, nonblank)

	hasPathSep = F.Bind2nd(strings.Contains, "/")
	isDotName  = F.Pipe1(predord.StrEq("."), P.Or(predord.StrEq("..")))
	// bareName holds when the name has no directory part, so that the S3 key
	// stays under --s3-bucket-path and --batch.
	bareName = F.Pipe2(
		nonblank,
		P.And(P.Not(hasPathSep)),
		P.And(P.Not(isDotName)),
	)
	hasBareInput = F.Flow2(stateInput.Get, bareName)
	requireStore = E.FromPredicate(hasStore, F.Constant1[State](errNoStore))
)

// validateBucket checks the flags that only bucket mode requires: the S3
// credentials, a batch, and a bare input file name.
func validateBucket(s State) E.Either[error, State] {
	return F.Pipe3(
		s,
		E.FromPredicate(requiredS3Options, F.Constant1[State](errS3Spec)),
		E.Chain(E.FromPredicate(hasBatch, F.Constant1[State](errMissingBatch))),
		E.Chain(E.FromPredicate(hasBareInput, F.Constant1[State](errBucketName))),
	)
}

// inputKey is the object key <s3-bucket-path>/<batch>/<input>.
func inputKey(s State) string {
	prefix := stateS3BucketPath.Get(s)
	batch := stateBatch.Get(s)
	name := stateInput.Get(s)
	return path.Join(prefix, batch, name)
}

func asObjectStore(c *objstore.Client) ObjectStore { return c }

func dialMinioStore(s State) IOE.IOEither[error, ObjectStore] {
	server := stateS3Server.Get(s)
	port := stateS3Port.Get(s)
	accessKey := stateAccessKey.Get(s)
	secretKey := stateSecretKey.Get(s)
	return F.Pipe1(
		objstore.Dial(server, port, accessKey, secretKey),
		IOE.Map[error](asObjectStore),
	)
}

func openObjectError(object string, err error) error {
	return fmt.Errorf("open object %s: %w", object, err)
}

// EnsureStore checks the bucket flags and connects to S3/MinIO when
// --input-source is bucket and s has no store. Otherwise it returns the store
// of s, which is nil in folder mode.
func EnsureStore(s State) IOE.IOEither[error, ObjectStore] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.ChainEitherK(F.Pipe1(isBucket, P.Fold(E.Of[error, State], validateBucket))),
		IOE.Chain(F.Pipe1(
			needsMinio,
			P.Fold(F.Flow2(stateL.Store.Get, IOE.Of[error, ObjectStore]), dialMinioStore),
		)),
	)
}

func getS3Object(s State) IOE.IOEither[error, io.ReadCloser] {
	ctx := stateL.Context.Get(s)
	store := stateL.Store.Get(s)
	bucket := stateS3Bucket.Get(s)
	key := inputKey(s)
	object := bucket + "/" + key
	return F.Pipe1(
		store.OpenObject(ctx, bucket, key),
		IOE.MapLeft[io.ReadCloser](F.Bind1st(openObjectError, object)),
	)
}

// openS3Reader opens the input object of s in the object store of s.
func openS3Reader(s State) IOE.IOEither[error, io.ReadCloser] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(getS3Object),
	)
}

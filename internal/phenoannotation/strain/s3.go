package strain

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"path"
	"regexp"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	P "github.com/IBM/fp-go/v2/predicate"
	ioeutils "github.com/dictyBase/fp-go-loom/ioeitherutils"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
	"github.com/minio/minio-go/v6"
)

const csvContentType = "text/csv"

type minioStore struct {
	client *minio.Client
}

func errorResponseCode(r minio.ErrorResponse) string { return r.Code }

func (m minioStore) ObjectExists(ctx context.Context, bucket, key string) (bool, error) {
	_, err := m.client.StatObjectWithContext(ctx, bucket, key, minio.StatObjectOptions{})
	return E.UnwrapError(F.Pipe1(
		E.TryCatchError(true, err),
		E.OrElse(recoverMissingObject),
	))
}

func (m minioStore) GetObject(ctx context.Context, bucket, key string) ([]byte, error) {
	return E.UnwrapError(F.Pipe2(
		IOE.TryCatchError(func() (*minio.Object, error) {
			return m.client.GetObjectWithContext(ctx, bucket, key, minio.GetObjectOptions{})
		}),
		IOEF.ReadAll[*minio.Object],
		ioeutils.ToEither[error, []byte],
	))
}

func (m minioStore) PutObject(ctx context.Context, bucket, key string, data []byte) error {
	var opts minio.PutObjectOptions
	opts.ContentType = csvContentType
	_, err := m.client.PutObjectWithContext(
		ctx,
		bucket,
		key,
		bytes.NewReader(data),
		int64(len(data)),
		opts,
	)
	return err
}

var (
	isFolderSource = F.Flow2(stateInputSource.Get, predord.StrEq(sourceFolder))
	isBucketSource = F.Flow2(stateInputSource.Get, predord.StrEq(sourceBucket))
	validSource    = F.Pipe1(isFolderSource, P.Or(isBucketSource))
	hasStore       = F.Flow2(stateL.Store.Get, P.IsNonZero[ObjectStore]())
	needsMinio     = F.Pipe1(isBucketSource, P.And(P.Not(hasStore)))

	isNoSuchKey = F.Flow3(
		minio.ToErrorResponse,
		errorResponseCode,
		predord.StrEq("NoSuchKey"),
	)
	recoverMissingObject = F.Pipe1(
		isNoSuchKey,
		P.Fold(E.Left[bool, error], F.Constant1[error](E.Right[error](false))),
	)

	requiredS3Options = F.Pipe5(
		F.Flow2(stateS3Bucket.Get, nonblank),
		P.And(F.Flow2(stateS3OutPath.Get, nonblank)),
		P.And(F.Flow2(stateS3Server.Get, nonblank)),
		P.And(F.Flow2(stateS3Port.Get, nonblank)),
		P.And(F.Flow2(stateAccessKey.Get, nonblank)),
		P.And(F.Flow2(stateSecretKey.Get, nonblank)),
	)
	validS3IfBucket = F.Pipe1(P.Not(isBucketSource), P.Or(requiredS3Options))

	batchName          = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]*$")
	validBatchIfBucket = F.Pipe1(
		P.Not(isBucketSource),
		P.Or(F.Flow2(stateBatch.Get, batchName.MatchString)),
	)

	isDotName = F.Pipe1(predord.StrEq("."), P.Or(predord.StrEq("..")))
	// bareName holds when the name has no directory part, so that S3 keys are
	// built under --s3-bucket-path/--s3-out-path and --batch.
	bareName = F.Pipe1(
		F.Flow2(path.Dir, predord.StrEq(".")),
		P.And(P.Not(isDotName)),
	)
	bareNamesIfBucket = F.Pipe1(
		P.Not(isBucketSource),
		P.Or(F.Pipe1(
			F.Flow2(stateInput.Get, bareName),
			P.And(F.Flow2(stateOut.Get, bareName)),
		)),
	)
	requireStore = E.FromPredicate(hasStore, F.Constant1[State](errNoStore))
)

func inputKey(s State) string {
	return path.Join(stateS3BucketPath.Get(s), stateBatch.Get(s), stateInput.Get(s))
}

func outputKey(s State) string {
	return path.Join(stateS3OutPath.Get(s), stateBatch.Get(s), stateOut.Get(s))
}

func wrapMinioClient(c *minio.Client) ObjectStore {
	var store minioStore
	store.client = c
	return store
}

func newMinioStoreError(endpoint string, err error) error {
	return fmt.Errorf("connect S3/MinIO %s: %w", endpoint, err)
}

func dialMinioStore(s State) IOE.IOEither[error, ObjectStore] {
	endpoint := net.JoinHostPort(stateS3Server.Get(s), stateS3Port.Get(s))
	return F.Pipe2(
		IOE.TryCatchError(func() (*minio.Client, error) {
			return minio.New(
				endpoint,
				stateAccessKey.Get(s),
				stateSecretKey.Get(s),
				false,
			)
		}),
		IOE.Map[error](wrapMinioClient),
		IOE.MapLeft[ObjectStore](F.Bind1st(newMinioStoreError, endpoint)),
	)
}

func attachMinioStore(s State) IOE.IOEither[error, State] {
	return F.Pipe2(
		s,
		IOE.Of[error, State],
		IOE.Bind(stateL.Store.Set, dialMinioStore),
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

func newOutExistsError(s State, _ bool) error {
	return fmt.Errorf("%w: s3://%s/%s", errOutExists, stateS3Bucket.Get(s), outputKey(s))
}

func statS3Output(s State) IOE.IOEither[error, bool] {
	bucket := stateS3Bucket.Get(s)
	key := outputKey(s)
	return IOE.TryCatchError(func() (bool, error) {
		return stateL.Store.Get(s).ObjectExists(stateL.Context.Get(s), bucket, key)
	})
}

func rejectExistingS3Out(s State) IOE.IOEither[error, State] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(statS3Output),
		IOE.ChainEitherK(E.FromPredicate(P.IsZero[bool](), F.Bind1st(newOutExistsError, s))),
		IOE.Map[error](F.Constant1[bool](s)),
	)
}

// RejectExistingOut stops in bucket mode before any strain is created when the
// batch output object already exists. In folder mode it returns the state unchanged.
func RejectExistingOut(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(isBucketSource, P.Fold(IOE.Of[error, State], rejectExistingS3Out))),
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

func writeS3Bytes(s State, data []byte) IOE.IOEither[error, []byte] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(requireStore),
		IOE.Chain(F.Bind2nd(putS3Object, data)),
	)
}

func getS3Object(s State) IOE.IOEither[error, []byte] {
	bucket := stateS3Bucket.Get(s)
	key := inputKey(s)
	return IOE.TryCatchError(func() ([]byte, error) {
		return stateL.Store.Get(s).GetObject(stateL.Context.Get(s), bucket, key)
	})
}

func putS3Object(s State, data []byte) IOE.IOEither[error, []byte] {
	bucket := stateS3Bucket.Get(s)
	key := outputKey(s)
	return IOE.TryCatchError(func() ([]byte, error) {
		return data, stateL.Store.Get(s).PutObject(stateL.Context.Get(s), bucket, key, data)
	})
}

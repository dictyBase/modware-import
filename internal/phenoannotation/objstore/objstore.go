// Package objstore reads and writes raw CSV objects in S3/MinIO.
package objstore

import (
	"bytes"
	"context"
	"fmt"
	"net"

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

// Store reads and writes raw CSV objects in S3/MinIO.
type Store interface {
	ObjectExists(ctx context.Context, bucket, key string) (bool, error)
	GetObject(ctx context.Context, bucket, key string) ([]byte, error)
	PutObject(ctx context.Context, bucket, key string, data []byte) error
}

type minioStore struct {
	client *minio.Client
}

func errorResponseCode(r minio.ErrorResponse) string { return r.Code }

var (
	isNoSuchKey = F.Flow3(
		minio.ToErrorResponse,
		errorResponseCode,
		predord.StrEq("NoSuchKey"),
	)
	recoverMissingObject = F.Pipe1(
		isNoSuchKey,
		P.Fold(E.Left[bool, error], F.Constant1[error](E.Right[error](false))),
	)
)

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

func wrapMinioClient(c *minio.Client) Store {
	var store minioStore
	store.client = c
	return store
}

func newMinioStoreError(endpoint string, err error) error {
	return fmt.Errorf("connect S3/MinIO %s: %w", endpoint, err)
}

// Dial connects to an S3/MinIO server and returns a Store.
func Dial(server, port, accessKey, secretKey string) IOE.IOEither[error, Store] {
	endpoint := net.JoinHostPort(server, port)
	return F.Pipe2(
		IOE.TryCatchError(func() (*minio.Client, error) {
			return minio.New(endpoint, accessKey, secretKey, false)
		}),
		IOE.Map[error](wrapMinioClient),
		IOE.MapLeft[Store](F.Bind1st(newMinioStoreError, endpoint)),
	)
}

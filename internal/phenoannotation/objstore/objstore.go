// Package objstore reads raw CSV objects from S3/MinIO.
package objstore

import (
	"context"
	"fmt"
	"io"
	"net"

	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	"github.com/minio/minio-go/v6"
)

// Client reads raw CSV objects from S3/MinIO.
type Client struct {
	client *minio.Client
}

// NewClient wraps an existing MinIO client.
//
// fp-go:allow-struct-literal thin adapter constructor wrapping third-party minio.Client
func NewClient(client *minio.Client) *Client {
	return &Client{client: client}
}

// OpenObject returns a stream that the caller must close.
func (c *Client) OpenObject(
	ctx context.Context,
	bucket, key string,
) IOE.IOEither[error, io.ReadCloser] {
	return IOE.TryCatchError(func() (io.ReadCloser, error) {
		return c.client.GetObjectWithContext(ctx, bucket, key, minio.GetObjectOptions{})
	})
}

func newMinioStoreError(endpoint string, err error) error {
	return fmt.Errorf("connect S3/MinIO %s: %w", endpoint, err)
}

// Dial connects to an S3/MinIO server and returns a Client.
func Dial(server, port, accessKey, secretKey string) IOE.IOEither[error, *Client] {
	endpoint := net.JoinHostPort(server, port)
	return F.Pipe2(
		IOE.TryCatchError(func() (*minio.Client, error) {
			return minio.New(endpoint, accessKey, secretKey, false)
		}),
		IOE.Map[error](NewClient),
		IOE.MapLeft[*Client](F.Bind1st(newMinioStoreError, endpoint)),
	)
}

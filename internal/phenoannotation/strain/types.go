// Package strain creates stocks and adds their phenotype annotations.
package strain

import (
	"errors"
	"io"
	"log/slog"
	"os"

	R "github.com/IBM/fp-go/v2/record"
	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
	"google.golang.org/grpc"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.4 lens --dir . --filename gen_lens.go

const sourceBucket = "bucket"

var (
	errS3Spec = errors.New(
		"--s3-server-port, --access-key, and --secret-key are required in bucket mode",
	)
	errMissingBatch = errors.New("--batch is required in bucket mode")
	errEmptyInput   = errors.New("input CSV has no data rows")
	errNoStore      = errors.New("bucket mode has no S3/MinIO object store")
	errBucketName   = errors.New(
		"--input must be a bare file name in bucket mode",
	)
)

// ObjectStore reads and writes raw CSV objects in S3/MinIO.
type ObjectStore = objstore.Store

// Record shares the normalized CSV schema with the phenotype loader.
type Record = phenotype.Record

// Created pairs a descriptor with its newly generated DBS strain ID.
// fp-go:Lens
type Created struct {
	Descriptor string
	StrainID   string
}

// Options holds the command options of one create-strains run.
// fp-go:Lens
type Options struct {
	Input          string
	InputSource    string
	S3Bucket       string
	S3BucketPath   string
	Batch          string
	S3Server       string
	S3ServerPort   string
	AccessKey      string
	SecretKey      string
	StockHost      string
	StockPort      string
	AnnoHost       string
	AnnoPort       string
	Depositor      string
	Species        string
	StrainProperty string
}

// Stats holds planned and actual creation counts for one create-strains run.
// fp-go:Lens
type Stats struct {
	TotalStrains      int
	TotalPhenotypes   int
	CreatedStrains    int
	CreatedPhenotypes int
}

// Connections holds the open gRPC channels and service clients for one run.
// fp-go:Lens
type Connections struct {
	StockConn *grpc.ClientConn
	AnnoConn  *grpc.ClientConn
	Stock     pb.StockServiceClient
	Anno      anno.TaggedAnnotationServiceClient
}

// Resources holds the outside resources that the Before hook opens for one run.
// LogFile is nil when the run logs only to stderr. Store is nil in folder mode.
// fp-go:Lens
type Resources struct {
	Conns   Connections
	Logger  *slog.Logger
	LogFile *os.File
	Store   ObjectStore
	Input   io.ReadCloser
}

// State carries the options, dependencies, and results of one run.
// fp-go:Lens
type State struct {
	phenotype.State
	Options Options
	Groups  R.Record[string, []Record]
	Stats   Stats
	// Input is the open CSV stream. The Before hook opens it, and ReadInput
	// only reads it.
	Input io.ReadCloser
}

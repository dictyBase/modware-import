// Package phenotype appends phenotype annotations from a normalized CSV file
// to the annotation service.
package phenotype

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"

	IOE "github.com/IBM/fp-go/v2/ioeither"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
)

// ObjectStore reads and writes text objects in S3/MinIO.
type ObjectStore interface {
	// OpenObject returns a stream that the caller must close.
	OpenObject(ctx context.Context, bucket, key string) IOE.IOEither[error, io.ReadCloser]
	// PutFile uploads a local file as a text object in bucket at key.
	PutFile(ctx context.Context, bucket, key, filePath string) IOE.IOEither[error, struct{}]
}

//go:generate go run github.com/IBM/fp-go/v2@v2.13.4 lens --dir . --filename gen_lens.go

const (
	sourceBucket          = "bucket"
	phenotypeResourceType = "phenotype"
)

var (
	errEmptyInput     = errors.New("input CSV has no data rows")
	errMissingStrains = errors.New("strains not found")
	errS3Spec         = errors.New(
		"--s3-server-port, --access-key, and --secret-key are required in bucket mode",
	)
	errMissingBatch = errors.New("--batch is required in bucket mode")
	errNoStore      = errors.New("bucket mode has no S3/MinIO object store")
	errBucketName   = errors.New("--input must be a bare file name in bucket mode")
)

// Record is one row of phenotype.csv or new-strain.csv.
// fp-go:Lens
type Record struct {
	StrainID   string `bun:"strain_id"`
	Descriptor string `bun:"descriptor"`
	PhenoID    string `bun:"pheno_id"`
	AssayID    string `bun:"assay_id"`
	EnvID      string `bun:"env_id"`
	Note       string `bun:"note"`
	PMID       string `bun:"pmid"`
	AssignedBy string `bun:"assigned_by"`
}

// Options holds the command options of one create-phenotypes run.
// fp-go:Lens
type Options struct {
	Input        string
	InputSource  string
	S3Bucket     string
	S3BucketPath string
	Batch        string
	// Command is the subcommand name, which starts the name of the log object.
	Command string
	// LogBucketPath is the key prefix of the log object in S3Bucket.
	LogBucketPath string
	S3Server      string
	S3ServerPort  string
	AccessKey     string
	SecretKey     string
	StockHost     string
	StockPort     string
	AnnoHost      string
	AnnoPort      string
}

// Stats holds planned, created, and skipped counts for one create-phenotypes run.
// fp-go:Lens
type Stats struct {
	TotalPhenotypes   int
	CreatedPhenotypes int
	SkippedPhenotypes int
}

// StrainCheck is the result of checking one strain ID in the stock service.
// fp-go:Lens
type StrainCheck struct {
	ID    string
	Found bool
}

// Connections holds the open gRPC channels and service clients for one run.
// fp-go:Lens
type Connections struct {
	StockConn *grpc.ClientConn
	AnnoConn  *grpc.ClientConn
	Stock     stockpb.StockServiceClient
	Anno      annopb.TaggedAnnotationServiceClient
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
// The create-strains State embeds it for the shared context, object store,
// service clients, and logger.
// fp-go:Lens
type State struct {
	Context context.Context
	Options Options
	Store   ObjectStore
	Stock   stockpb.StockServiceClient
	Anno    annopb.TaggedAnnotationServiceClient
	Rows    []Record
	Logger  *slog.Logger
	Stats   Stats
	// Input is the open CSV stream. The Before hook opens it, and ReadInput
	// only reads it.
	Input io.ReadCloser
	// LogFilePath is the local path of Resources.LogFile when logging to a file.
	LogFilePath string
}

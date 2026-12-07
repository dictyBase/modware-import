// Package strain creates new stock strains from normalized phenotype CSV files
// and writes a resolved CSV with the generated DBS identifiers.
package strain

import (
	"context"
	"errors"

	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.3 lens --dir . --filename gen_lens.go

const (
	sourceFolder = "folder"
	sourceBucket = "bucket"
)

var (
	errSpec = errors.New(
		"--input, --out, --stock-grpc-host, --stock-grpc-port, --depositor, and --species must not be blank",
	)
	errBadSource = errors.New("--input-source must be folder or bucket")
	errS3Spec    = errors.New(
		"--s3-bucket, --s3-out-path, --s3-server, --s3-server-port, " +
			"--access-key, and --secret-key must not be blank in bucket mode",
	)
	errBadBatch = errors.New(
		"--batch must be one folder name of letters, digits, '.', '_', or '-' in bucket mode",
	)
	errBadDepositor = errors.New("--depositor must be a valid email address")
	errSamePath     = errors.New("--out must not be the same path as --input")
	errNoHeader     = errors.New("missing CSV header")
	errBadHeader    = errors.New("unexpected CSV header")
	errEmptyInput   = errors.New("input CSV has no data rows")
	errBadResponse  = errors.New("stock service returned an invalid strain ID")
	errOutIsDir     = errors.New("--out must name a file, not an existing directory")
	errOutExists    = errors.New(
		"output already exists for this batch; " +
			"a rerun creates duplicate strains, so use a new --batch or remove the old output",
	)
	errNoStore    = errors.New("bucket mode has no S3/MinIO object store")
	errBucketName = errors.New(
		"--input and --out must be bare file names in bucket mode; " +
			"set the key prefixes with --s3-bucket-path and --s3-out-path",
	)
)

// ObjectStore reads and writes raw CSV objects in S3/MinIO.
type ObjectStore interface {
	ObjectExists(ctx context.Context, bucket, key string) (bool, error)
	GetObject(ctx context.Context, bucket, key string) ([]byte, error)
	PutObject(ctx context.Context, bucket, key string, data []byte) error
}

// Record is one row of new-strain.csv or the resolved output CSV.
// fp-go:Lens
type Record struct {
	StrainID   string
	Descriptor string
	PhenoID    string
	AssayID    string
	EnvID      string
	Note       string
	PMID       string
	AssignedBy string
}

// Spec holds one deduplicated strain creation request.
// fp-go:Lens
type Spec struct {
	Descriptor   string
	CreatedBy    string
	Publications []string
}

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
	Out            string
	InputSource    string
	S3Bucket       string
	S3BucketPath   string
	Batch          string
	S3OutPath      string
	S3Server       string
	S3ServerPort   string
	AccessKey      string
	SecretKey      string
	StockHost      string
	StockPort      string
	Depositor      string
	Species        string
	StrainProperty string
}

// State carries the options, dependencies, and results of one run.
// fp-go:Lens
type State struct {
	Context  context.Context
	Options  Options
	Store    ObjectStore
	Client   pb.StockServiceClient
	Rows     []Record
	Specs    []Spec
	Created  []Created
	Resolved []Record
}

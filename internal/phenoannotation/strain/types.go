// Package strain creates stocks and adds their phenotype annotations.
package strain

import (
	"context"
	"errors"
	"log/slog"

	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.4 lens --dir . --filename gen_lens.go

const (
	sourceFolder = "folder"
	sourceBucket = "bucket"
)

var (
	errSpec = errors.New(
		"input, service hosts and ports, depositor, and species must not be blank",
	)
	errBadSource = errors.New("--input-source must be folder or bucket")
	errS3Spec    = errors.New(
		"--s3-bucket, --s3-bucket-path, --s3-server, --s3-server-port, " +
			"--access-key, and --secret-key must not be blank in bucket mode",
	)
	errBadBatch = errors.New(
		"--batch must be one folder name of letters, digits, '.', '_', or '-' in bucket mode",
	)
	errBadDepositor = errors.New("--depositor must be a valid email address")
	errNoHeader     = errors.New("missing CSV header")
	errBadHeader    = errors.New("unexpected CSV header")
	errEmptyInput   = errors.New("input CSV has no data rows")
	errBadResponse  = errors.New("stock service returned an invalid strain ID")
	errNoStore      = errors.New("bucket mode has no S3/MinIO object store")
	errBucketName   = errors.New(
		"--input must be a bare file name in bucket mode",
	)
)

// ObjectStore reads and writes raw CSV objects in S3/MinIO.
type ObjectStore = objstore.Store

// Record shares the normalized CSV schema with the phenotype loader.
type Record = phenotype.Record

// Spec holds one deduplicated strain creation request.
// fp-go:Lens
type Spec struct {
	Descriptor   string
	CreatedBy    string
	Publications []string
	Rows         []Record
}

// Created pairs a descriptor with its newly generated DBS strain ID.
// fp-go:Lens
type Created struct {
	Descriptor string
	StrainID   string
	Report     []phenotype.Planned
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

// State carries the options, dependencies, and results of one run.
// fp-go:Lens
type State struct {
	Context context.Context
	Options Options
	Store   ObjectStore
	Client  pb.StockServiceClient
	Rows    []Record
	Specs   []Spec
	Created []Created
	Anno    anno.TaggedAnnotationServiceClient
	Logger  *slog.Logger
}

// Package phenotype appends phenotype annotations from normalized CSV files
// to the annotation service and writes a load report CSV.
package phenotype

import (
	"context"
	"errors"

	O "github.com/IBM/fp-go/v2/option"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
	"golang.org/x/exp/collection/set"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.3 lens --dir . --filename gen_lens.go

const (
	sourceFolder      = "folder"
	sourceBucket      = "bucket"
	ontoPhenotype     = "Dicty Phenotypes"
	ontoAssay         = "Dictyostelium Assay"
	ontoEnv           = "Dicty Environment"
	ontoDictyAnno     = "dicty_annotation"
	tagPubmedID       = "pubmed id"
	tagPublicNote     = "public note"
	termNoValue       = "novalue"
	annoResourceType  = "annotation"
	statusCreated     = "created"
	statusSkipped     = "skipped"
	statusWouldCreate = "would-create"
	listPageLimit     = int64(100)
	keySep            = "\x1f"
)

var (
	errSpec = errors.New(
		"--phenotype-input, --out, --stock-grpc-host, --stock-grpc-port, " +
			"--annotation-grpc-host, and --annotation-grpc-port must not be blank",
	)
	errBadSource = errors.New("--input-source must be folder or bucket")
	errS3Spec    = errors.New(
		"--s3-bucket, --s3-bucket-path, --s3-out-path, --s3-server, --s3-server-port, " +
			"--access-key, and --secret-key must not be blank in bucket mode",
	)
	errBadBatch = errors.New(
		"--batch must be one folder name of letters, digits, '.', '_', or '-' in bucket mode",
	)
	errBucketName = errors.New(
		"--phenotype-input, --created-input, and --out must be bare file names in bucket mode; " +
			"set the key prefixes with --s3-bucket-path and --s3-out-path",
	)
	errSamePath       = errors.New("--out must differ from --phenotype-input and --created-input")
	errOutIsDir       = errors.New("--out must name a file, not an existing directory")
	errNoHeader       = errors.New("missing CSV header")
	errBadHeader      = errors.New("unexpected CSV header")
	errEmptyInput     = errors.New("input CSVs have no data rows")
	errNoStore        = errors.New("bucket mode has no S3/MinIO object store")
	errMissingStrains = errors.New("strains not found")
	errBadTerms       = errors.New("unknown or obsolete terms")
)

// Record is one row of phenotype.csv or created-strain.csv.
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

// Options holds the command options of one load-phenotypes run.
// fp-go:Lens
type Options struct {
	PhenotypeInput string
	CreatedInput   string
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
	AnnoHost       string
	AnnoPort       string
	DryRun         bool
}

// PhenoKey identifies one phenotype annotation on a strain by strain ID and
// phenotype ontology term name.
// fp-go:Lens
type PhenoKey struct {
	StrainID  string
	PhenoTerm string
}

// Existing holds the active (strain_id, phenotype_term) set and per-strain
// next available ranks read from the annotation service.
// fp-go:Lens
type Existing struct {
	Phenos    set.Set[PhenoKey]
	NextRanks map[string]int64
}

// Planned is one input row paired with its planned rank, status, and created group ID.
// fp-go:Lens
type Planned struct {
	Record  Record
	Rank    int64
	Status  string
	GroupID string
}

// planAcc carries the per-strain next ranks and planned rows during BuildPlan.
// fp-go:Lens
type planAcc struct {
	Ranks map[string]int64
	Out   []Planned
}

// rowAttempt carries created annotation IDs, group ID, and any error during one row write.
// fp-go:Lens
type rowAttempt struct {
	IDs     []string
	GroupID string
	Err     O.Option[error]
}

// Summary holds the counts and metadata printed at the end of a run.
// fp-go:Lens
type Summary struct {
	Rows        int
	Created     int
	WouldCreate int
	Skipped     int
	DryRun      bool
	Out         string
}

// State carries the options, dependencies, and results of one run.
// fp-go:Lens
type State struct {
	Context   context.Context
	Options   Options
	Store     objstore.Store
	Stock     stockpb.StockServiceClient
	Anno      annopb.TaggedAnnotationServiceClient
	Rows      []Record
	StrainIDs []string
	Labels    map[string]string
	Existing  Existing
	Plan      []Planned
	Report    []Planned
}

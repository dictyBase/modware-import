// Package phenotype appends phenotype annotations from normalized CSV files
// to the annotation service and writes a load report CSV.
package phenotype

import (
	"context"
	"errors"

	mapset "github.com/deckarep/golang-set/v3"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.4 lens --dir . --filename gen_lens.go

const (
	sourceFolder          = "folder"
	sourceBucket          = "bucket"
	phenotypeResourceType = "phenotype"
	statusCreated         = "created"
	statusSkipped         = "skipped"
	statusWouldCreate     = "would-create"
	statusObsolete        = "obsolete-term"
	// Ontology names of the term columns, as the annotation service stores them.
	phenotypeOntology   = "Dicty Phenotypes"
	assayOntology       = "Dictyostelium Assay"
	environmentOntology = "Dicty Environment"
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
	errEmptyInput     = errors.New("input CSVs have no data rows")
	errNoStore        = errors.New("bucket mode has no S3/MinIO object store")
	errMissingStrains = errors.New("strains not found")
	errMissingTerms   = errors.New("ontology terms not found")
)

// Record is one row of phenotype.csv or created-strain.csv.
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

// StrainCheck is the result of checking one strain ID in the stock service.
// fp-go:Lens
type StrainCheck struct {
	ID    string
	Found bool
}

// TermRef names one ontology term that a row uses.
// fp-go:Lens
type TermRef struct {
	Ontology string
	ID       string
}

// TermCheck is the result of the lookup of one term in the annotation service.
// fp-go:Lens
type TermCheck struct {
	Ref    TermRef
	Status string
}

// Planned is one input row paired with its assigned rank, status, and created
// group ID. ObsoleteTerms lists the obsolete term IDs of a skipped row.
// fp-go:Lens
type Planned struct {
	Record        Record
	Rank          int64
	Status        string
	GroupID       string
	ObsoleteTerms string
}

// Summary holds the counts and metadata printed at the end of a run.
// fp-go:Lens
type Summary struct {
	Rows        int
	Created     int
	WouldCreate int
	Skipped     int
	Obsolete    int
	DryRun      bool
	Out         string
}

// State carries the options, dependencies, and results of one run.
// fp-go:Lens
type State struct {
	Context context.Context
	Options Options
	Store   objstore.Store
	Stock   stockpb.StockServiceClient
	Anno    annopb.TaggedAnnotationServiceClient
	Rows    []Record
	// Obsolete holds the CSV IDs (DDPHENO:0000001) of the obsolete terms
	// that the rows use.
	Obsolete mapset.Set[string]
	Report   []Planned
}

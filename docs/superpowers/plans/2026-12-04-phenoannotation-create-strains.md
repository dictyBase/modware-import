# Phenotype annotation create-strains: implementation plan

> **For agentic workers:** Use `superpowers:subagent-driven-development` or `superpowers:executing-plans` to do this plan one task at a time. Each step uses a checkbox (`- [ ]`). Do not create git commits unless the user explicitly asks for commits.

**Goal:** Add a `create-strains` subcommand to `cmd/phenoannotation/main.go` that creates new stock strains from `new-strain.csv` (local folder or S3/MinIO bucket) and writes a resolved CSV file with generated DBS strain IDs.

**Architecture:** The `internal/phenoannotation/strain` package mirrors `internal/phenoannotation/normalize`. It validates options and CSV rows before any gRPC call. It reads and writes CSV files through local `IOEF` calls in `folder` mode or through `minio-go/v6` in `bucket` mode for Kubernetes Jobs. It deduplicates rows by exact descriptor in first-occurrence order, calls `StockServiceClient.CreateStrain` sequentially with `IOE.TraverseArraySeq` over an `IOE.WithResource` gRPC connection, and resolves every input row.

**Tech Stack:** Go 1.26.11, `github.com/urfave/cli/v3` v3.14.0, `github.com/IBM/fp-go/v2` v2.13.3, `github.com/dictyBase/fp-go-loom` v0.10.0, `github.com/dictyBase/go-genproto/dictybaseapis/stock`, `github.com/minio/minio-go/v6`, `google.golang.org/grpc`, and `encoding/csv`.

**Spec / Basis:** Confirmed user requirements from this session define the contract. The command deduplicates by exact descriptor, writes a separate eight-column resolved CSV via `--out`, supports `--input-source folder|bucket` with S3/MinIO read and write for Kubernetes/Dagu jobs, uses flag defaults for `--depositor`, `--species`, and `--strain-property`, and calls `CreateStrain` without pre-lookup. Inspection of `go-genproto` `NewStrainAttributes.Validate()`, `../modware-stock`, `internal/datasource/s3/client.go`, and `pheno_normalize/new-strain.csv` (71 rows, 29 unique descriptors) verified these constraints.

**Worktree:** `.worktrees/phenoannotation-create-strains` on branch `feat/phenoannotation-create-strains` from `develop` (`821f69b4`).

## Table of Contents

- [Global constraints](#global-constraints)
- [Review focus](#review-focus)
- [Command and input contract](#command-and-input-contract)
- [Stock gRPC request contract](#stock-grpc-request-contract)
- [File map](#file-map)
- [Implementation tasks](#implementation-tasks)
  - [Task 1: Types, generated lenses, S3 store, options, and CSV IO](#task-1-types-generated-lenses-s3-store-options-and-csv-io)
  - [Task 2: Descriptor groups and row resolution](#task-2-descriptor-groups-and-row-resolution)
  - [Task 3: Managed stock gRPC client and sequential creation](#task-3-managed-stock-grpc-client-and-sequential-creation)
  - [Task 4: CLI action, plain main setup, and functional gates](#task-4-cli-action-plain-main-setup-and-functional-gates)
- [Reference implementation](#reference-implementation)
  - [internal/phenoannotation/strain/types.go](#internalphenoannotationstraintypesgo)
  - [internal/phenoannotation/strain/optics.go](#internalphenoannotationstrainopticsgo)
  - [internal/phenoannotation/strain/s3.go](#internalphenoannotationstrains3go)
  - [internal/phenoannotation/strain/csv.go](#internalphenoannotationstraincsvgo)
  - [internal/phenoannotation/strain/group.go](#internalphenoannotationstraingroupgo)
  - [internal/phenoannotation/strain/client.go](#internalphenoannotationstrainclientgo)
  - [internal/phenoannotation/strain/strain_test.go](#internalphenoannotationstrainstrain_testgo)
  - [internal/phenoannotation/cli/create_strains.go](#internalphenoannotationclicreate_strainsgo)
  - [internal/phenoannotation/cli/create_strains_test.go](#internalphenoannotationclicreate_strains_testgo)
  - [internal/phenoannotation/cli/gates_test.go](#internalphenoannotationcligates_testgo)
  - [cmd/phenoannotation/main.go](#cmdphenoannotationmaingo)
- [Verification record](#verification-record)

## Global constraints

- Use only `Option`, `Either`, `IO`, and `IOEither` for effects. Keep the alias `IOE` for `ioeither` and `IOEF` for `ioeither/file`.
- Keep `cmd/phenoannotation/main.go` as a plain `urfave/cli/v3` command definition. Exclude `cmd/phenoannotation` from `pipelinecheck` and `loomcheck`.
- Generate optics with `go generate ./internal/phenoannotation/strain` and keep `gen_lens.go` in sync with `types.go`.
- Pass every `pipelinecheck` rule, `loomcheck`, `golangci-lint fmt`, `golangci-lint run ./...`, `go test -race ./...`, and `gopls check -severity=hint`.
- Call `CreateStrain` once per unique exact descriptor in first-occurrence order. Never query `ListStrains` by descriptor and never retry automatically.
- Remote strain creation and CSV output are not atomic. A rerun creates new DBS IDs and can create duplicate strains in `modware-stock`.
- Do not contact a live stock or MinIO service in unit tests or process tests. Use in-process stubs and a loopback `grpc.NewServer` on `127.0.0.1:0`.

## Review focus

Each item names a failure mode and the test that verifies it.

1. A row in `new-strain.csv` already has a `strain_id`, has a blank `descriptor`, has an invalid `pmid`, or has a malformed `assigned_by` email. The command rejects the file before any RPC. `TestReadInputValidation` covers this case.
2. Two rows share the same `descriptor` but carry different `assigned_by` emails. The command rejects the batch before any RPC. `TestBuildSpecsAndResolveRows` covers this case.
3. A descriptor contains commas or brackets such as `[act15]:GFP:trafE(1-19,44-445)`. The command sends the exact text in `Label` without filter syntax. `TestNewStrainRequestAndValidation` and `TestProcess` cover this case.
4. Bucket mode runs in a Kubernetes Job with `--input-source bucket`. Missing S3 flags fail validation, and valid bucket runs read `path.Join(s3-bucket-path, input)` and write `path.Join(s3-bucket-path, out)`. `TestValidOptions` and `TestBucketModeReadAndPublish` cover this case.
5. The stock service returns a nil response, an empty ID, or a non-DBS ID, or the context cancels midway. The command stops further RPCs and writes no output file. `TestCreateStrainsErrorsAndCancellation` and `TestProcess` cover this case.
6. `CreateWithDial` completes. `IOE.WithResource` closes the gRPC client connection with `IOEF.Close`. `TestCreateWithDialClosesConn` observes `*stats.ConnEnd` directly with a bounded 3-second timeout.

## Command and input contract

```sh
# Local folder mode
phenoannotation create-strains \
  --stock-grpc-host 127.0.0.1 \
  --stock-grpc-port 9560

# Kubernetes Job bucket mode (env vars supply host, port, and MinIO credentials)
phenoannotation create-strains \
  --input-source bucket \
  --input new-strain.csv \
  --out created-strain.csv \
  --s3-bucket dictybase \
  --s3-bucket-path import/data/phenoannotation
```

| Flag | Default | Env var | Rule |
|---|---|---|---|
| `--input` | `pheno_normalize/new-strain.csv` | none | Local path or filename in bucket. Must not equal `--out`. |
| `--out` | `pheno_normalize/created-strain.csv` | none | Local path or filename in bucket. Must not be blank. |
| `--input-source` | `folder` | none | Must be `folder` or `bucket`. |
| `--s3-bucket` | `dictybase` | none | Required when `--input-source=bucket`. |
| `--s3-bucket-path` | `import/data/phenoannotation` | none | Key prefix inside bucket. |
| `--s3-server` | `minio` | `MINIO_SERVICE_HOST` | Required when `--input-source=bucket`. |
| `--s3-server-port` | none | `MINIO_SERVICE_PORT` | Required when `--input-source=bucket`. |
| `--access-key` | none | `user` | Required when `--input-source=bucket`. |
| `--secret-key` | none | `pass` | Required when `--input-source=bucket`. |
| `--stock-grpc-host` | none (required) | `STOCK_API_SERVICE_HOST` | Must not be blank. |
| `--stock-grpc-port` | none (required) | `STOCK_API_SERVICE_PORT` | Must not be blank. |
| `--depositor` | `dictystocks@northwestern.edu` | none | Must be a valid email address. |
| `--species` | `Dictyostelium discoideum` | none | Must not be blank. |
| `--strain-property` | `""` | none | Optional. An empty string lets `modware-stock` apply `"general strain"`. |

Input and output CSV rules:

- The header matches the eight-column schema from `normalize`:
  `strain_id,descriptor,pheno_id,assay_id,env_id,note,pmid,assigned_by`.
- Every data row must have an empty `strain_id`, a nonblank `descriptor`, a positive decimal `pmid`, and a valid email in `assigned_by`.
- Group rows by exact `descriptor` in first-occurrence order. Unique `pmid` values keep first-occurrence order in `Publications`.
- All rows for one descriptor must carry the same `assigned_by` value.
- On success, `Publish` writes the resolved eight-column CSV to disk (`folder` mode) or to S3/MinIO (`bucket` mode), leaves input untouched, and prints `rows=<N> created=<M> out=<path>`.
- Expected counts for `pheno_normalize/new-strain.csv`: 71 resolved rows and 29 `CreateStrain` RPC calls.

## Stock gRPC request contract

Each unique `Spec` sends one `pb.NewStrain` message to `StockServiceClient.CreateStrain`:

| Proto field | Source | Required by `NewStrainAttributes.Validate()` |
|---|---|---|
| `Data.Type` | `"strain"` | No |
| `Attributes.CreatedBy` | `Spec.CreatedBy` (from `assigned_by`) | Yes |
| `Attributes.UpdatedBy` | `Spec.CreatedBy` (from `assigned_by`) | Yes |
| `Attributes.Depositor` | `Options.Depositor` (`--depositor`) | Yes |
| `Attributes.Label` | `Spec.Descriptor` (exact `descriptor`) | Yes |
| `Attributes.Species` | `Options.Species` (`--species`) | Yes |
| `Attributes.Publications` | `Spec.Publications` (unique `pmid` list) | No |
| `Attributes.DictyStrainProperty` | `Options.StrainProperty` (`--strain-property`) | No |

Each response must contain a non-nil `Data` message whose `Id` matches `^DBS[0-9]{7}$`.

## File map

| Action | File | Responsibility |
|---|---|---|
| Create | `internal/phenoannotation/strain/types.go` | Sentinel errors, `ObjectStore`, domain records, `go:generate` directive. |
| Generate | `internal/phenoannotation/strain/gen_lens.go` | Generated optics from `go generate ./internal/phenoannotation/strain`. |
| Create | `internal/phenoannotation/strain/optics.go` | Generated lens instances and composed lenses from `State`. |
| Create | `internal/phenoannotation/strain/s3.go` | MinIO `ObjectStore` adapter, S3 option predicates, `EnsureStore`, and S3 read/write. |
| Create | `internal/phenoannotation/strain/csv.go` | `Valid`, `ReadInput`, `Publish`, and `PrintSummary` for folder and bucket modes. |
| Create | `internal/phenoannotation/strain/group.go` | Pure `BuildSpecs` deduplication and `ResolveRows`. |
| Create | `internal/phenoannotation/strain/client.go` | `Dial`, `newStrainRequest`, `CreateStrains`, and `CreateWithDial`. |
| Create | `internal/phenoannotation/strain/strain_test.go` | Unit, bucket-mode, connection-closure, and CLI process tests. |
| Create | `internal/phenoannotation/cli/create_strains.go` | `toStrainOptions` and `RunCreateStrains` pipeline entrypoint. |
| Create | `internal/phenoannotation/cli/create_strains_test.go` | CLI cancellation test for `RunCreateStrains`. |
| Modify | `internal/phenoannotation/cli/gates_test.go` | Add `"../strain"` to `roots`. |
| Modify | `cmd/phenoannotation/main.go` | Register `create-strains` with local and S3/MinIO flags. |

## Implementation tasks

Work inside `.worktrees/phenoannotation-create-strains`. Each task compiles and passes its tests on its own before the next task starts. For each task, add its tests first, observe the failure, add the implementation from [Reference implementation](#reference-implementation), and run the focused tests. Create git commits only when the user asks for commits.

### Task 1: Types, generated lenses, S3 store, options, and CSV IO

**Files:**
- Create: `internal/phenoannotation/strain/types.go`
- Generate: `internal/phenoannotation/strain/gen_lens.go`
- Create: `internal/phenoannotation/strain/optics.go`
- Create: `internal/phenoannotation/strain/s3.go`
- Create: `internal/phenoannotation/strain/csv.go`
- Create: `internal/phenoannotation/strain/strain_test.go` (helpers plus `TestCSVColumns`, `TestValidOptions`, `TestReadInputValidation`)

**Interfaces:**
- Produces: `ObjectStore`, `Record`, `Spec`, `Created`, `Options`, `State`, generated `Make*Lenses()`, composed lenses, `Valid`, `liveState`, `EnsureStore`, `ReadInput`, `Publish`, `PrintSummary`.

- [ ] **Step 1:** Add the helpers and `TestCSVColumns`, `TestValidOptions`, and `TestReadInputValidation` to `internal/phenoannotation/strain/strain_test.go`.
- [ ] **Step 2:** Run `go test ./internal/phenoannotation/strain -run '^Test(CSVColumns|ValidOptions|ReadInputValidation)$'`. Confirm that compilation fails because package `strain` does not exist.
- [ ] **Step 3:** Create `internal/phenoannotation/strain/types.go`.
- [ ] **Step 4:** Run `go generate ./internal/phenoannotation/strain`. Confirm that `internal/phenoannotation/strain/gen_lens.go` exists.
- [ ] **Step 5:** Create `internal/phenoannotation/strain/optics.go`, `s3.go`, and `csv.go`.
- [ ] **Step 6:** Run `go test -race ./internal/phenoannotation/strain -run '^Test(CSVColumns|ValidOptions|ReadInputValidation)$'`. Confirm that all three tests pass.

### Task 2: Descriptor groups and row resolution

**Files:**
- Create: `internal/phenoannotation/strain/group.go`
- Modify: `internal/phenoannotation/strain/strain_test.go` (add `TestBuildSpecsAndResolveRows` and `TestBucketModeReadAndPublish`)

**Interfaces:**
- Consumes: `Record`, `Spec`, `Created`, `State`, `EnsureStore`, `ReadInput`, `Publish`, and lenses from Task 1.
- Produces: `BuildSpecs(s State) E.Either[error, State]`, `ResolveRows(s State) E.Either[error, State]`.

- [ ] **Step 1:** Add `TestBuildSpecsAndResolveRows` and `TestBucketModeReadAndPublish` to `internal/phenoannotation/strain/strain_test.go`.
- [ ] **Step 2:** Run `go test ./internal/phenoannotation/strain -run '^Test(BuildSpecsAndResolveRows|BucketModeReadAndPublish)$'`. Confirm that compilation fails because `BuildSpecs` and `ResolveRows` do not exist yet.
- [ ] **Step 3:** Create `internal/phenoannotation/strain/group.go`.
- [ ] **Step 4:** Run `go test -race ./internal/phenoannotation/strain -run '^Test(BuildSpecsAndResolveRows|BucketModeReadAndPublish)$'`. Confirm that both tests pass.

### Task 3: Managed stock gRPC client and sequential creation

**Files:**
- Create: `internal/phenoannotation/strain/client.go`
- Modify: `internal/phenoannotation/strain/strain_test.go` (add `stubStockClient`, `fakeStockServer`, `connCloseTracker`, `startFakeGRPCServer`, `TestNewStrainRequestAndValidation`, `TestCreateStrainsErrorsAndCancellation`, `TestCreateWithDialClosesConn`)

**Interfaces:**
- Consumes: `State`, `Options`, `Spec`, `Created`, `liveState`, and lenses from Task 1.
- Produces: `Dial(s State) IOE.IOEither[error, *grpc.ClientConn]`, `CreateStrains(s State) IOE.IOEither[error, []Created]`, `CreateWithDial(s State) IOE.IOEither[error, []Created]`.

- [ ] **Step 1:** Add the test fakes and unit tests listed above to `internal/phenoannotation/strain/strain_test.go`.
- [ ] **Step 2:** Run `go test ./internal/phenoannotation/strain -run '^Test(NewStrainRequest|CreateStrains|CreateWithDial)'`. Confirm that compilation fails because `client.go` does not exist yet.
- [ ] **Step 3:** Create `internal/phenoannotation/strain/client.go`.
- [ ] **Step 4:** Run `go test -race ./internal/phenoannotation/strain`. Confirm that all unit tests pass.

### Task 4: CLI action, plain main setup, and functional gates

**Files:**
- Create: `internal/phenoannotation/cli/create_strains.go`
- Create: `internal/phenoannotation/cli/create_strains_test.go`
- Modify: `internal/phenoannotation/cli/gates_test.go`
- Modify: `cmd/phenoannotation/main.go`
- Modify: `internal/phenoannotation/strain/strain_test.go` (add `buildBinary`, `invokeEnv`, `TestProcess`)

**Interfaces:**
- Consumes: `strain.State`, `strain.Options`, `strain.MakeStateLenses`, `strain.MakeOptionsLenses`, `strain.Valid`, `strain.EnsureStore`, `strain.ReadInput`, `strain.BuildSpecs`, `strain.CreateWithDial`, `strain.ResolveRows`, `strain.Publish`, `strain.PrintSummary`.
- Produces: `cli.RunCreateStrains(ctx context.Context, c *cli.Command) error` and `phenoannotation create-strains`.

- [ ] **Step 1:** Create `internal/phenoannotation/cli/create_strains_test.go` and add `TestProcess` to `internal/phenoannotation/strain/strain_test.go`.
- [ ] **Step 2:** Run `go test ./internal/phenoannotation/cli -run TestCreateStrainsCancelledRun`. Confirm that compilation fails because `RunCreateStrains` does not exist yet.
- [ ] **Step 3:** Create `internal/phenoannotation/cli/create_strains.go`, update `internal/phenoannotation/cli/gates_test.go`, and update `cmd/phenoannotation/main.go`.
- [ ] **Step 4:** Run all verification gates at the worktree root:
  - `golangci-lint fmt`
  - `golangci-lint run ./...`
  - `go test -race ./...`
  - `gopls check -severity=hint` on every tracked, non-generated first-party `.go` file

## Reference implementation

### internal/phenoannotation/strain/types.go

```go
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
		"--s3-bucket, --s3-server, --s3-server-port, --access-key, and --secret-key must not be blank in bucket mode",
	)
	errBadDepositor = errors.New("--depositor must be a valid email address")
	errSamePath     = errors.New("--out must not be the same path as --input")
	errNoHeader     = errors.New("missing CSV header")
	errBadHeader    = errors.New("unexpected CSV header")
	errEmptyInput   = errors.New("input CSV has no data rows")
	errBadResponse  = errors.New("stock service returned an invalid strain ID")
)

// ObjectStore reads and writes raw CSV objects in S3/MinIO.
type ObjectStore interface {
	GetObject(bucket, key string) ([]byte, error)
	PutObject(bucket, key string, data []byte) error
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
```

### internal/phenoannotation/strain/optics.go

```go
package strain

import (
	F "github.com/IBM/fp-go/v2/function"
	L "github.com/IBM/fp-go/v2/optics/lens"
)

// Generated lenses for each record, and composed lenses from State.
var (
	recordL  = MakeRecordLenses()
	specL    = MakeSpecLenses()
	createdL = MakeCreatedLenses()
	optionsL = MakeOptionsLenses()
	stateL   = MakeStateLenses()

	stateInput        = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Input))
	stateOut          = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Out))
	stateInputSource  = F.Pipe1(stateL.Options, L.Compose[State](optionsL.InputSource))
	stateS3Bucket     = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3Bucket))
	stateS3BucketPath = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3BucketPath))
	stateS3Server     = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3Server))
	stateS3Port       = F.Pipe1(stateL.Options, L.Compose[State](optionsL.S3ServerPort))
	stateAccessKey    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.AccessKey))
	stateSecretKey    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.SecretKey))
	stateHost         = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockHost))
	statePort         = F.Pipe1(stateL.Options, L.Compose[State](optionsL.StockPort))
	stateDepositor    = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Depositor))
	stateSpecies      = F.Pipe1(stateL.Options, L.Compose[State](optionsL.Species))
)
```

### internal/phenoannotation/strain/s3.go

```go
package strain

import (
	"bytes"
	"fmt"
	"net"
	"path"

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

func (m minioStore) GetObject(bucket, key string) ([]byte, error) {
	return E.UnwrapError(F.Pipe2(
		IOE.TryCatchError(func() (*minio.Object, error) {
			return m.client.GetObject(bucket, key, minio.GetObjectOptions{})
		}),
		IOEF.ReadAll[*minio.Object],
		ioeutils.ToEither[error, []byte],
	))
}

func (m minioStore) PutObject(bucket, key string, data []byte) error {
	var opts minio.PutObjectOptions
	opts.ContentType = csvContentType
	_, err := m.client.PutObject(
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

	requiredS3Options = F.Pipe4(
		F.Flow2(stateS3Bucket.Get, nonblank),
		P.And(F.Flow2(stateS3Server.Get, nonblank)),
		P.And(F.Flow2(stateS3Port.Get, nonblank)),
		P.And(F.Flow2(stateAccessKey.Get, nonblank)),
		P.And(F.Flow2(stateSecretKey.Get, nonblank)),
	)
	validS3IfBucket = F.Pipe1(P.Not(isBucketSource), P.Or(requiredS3Options))
)

func s3Key(s State, name string) string {
	return path.Join(stateS3BucketPath.Get(s), name)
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
	return F.Pipe1(
		s,
		F.Pipe1(needsMinio, P.Fold(IOE.Of[error, State], attachMinioStore)),
	)
}

func readS3Bytes(s State) IOE.IOEither[error, []byte] {
	bucket := stateS3Bucket.Get(s)
	key := s3Key(s, stateInput.Get(s))
	return IOE.TryCatchError(func() ([]byte, error) {
		return stateL.Store.Get(s).GetObject(bucket, key)
	})
}

func writeS3Bytes(s State, data []byte) IOE.IOEither[error, []byte] {
	bucket := stateS3Bucket.Get(s)
	key := s3Key(s, stateOut.Get(s))
	return IOE.TryCatchError(func() ([]byte, error) {
		return data, stateL.Store.Get(s).PutObject(bucket, key, data)
	})
}
```

### internal/phenoannotation/strain/csv.go

```go
package strain

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	EQ "github.com/IBM/fp-go/v2/eq"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

// Column positions in new-strain.csv and the resolved output CSV.
const (
	colStrainID = iota
	colDescriptor
	colPhenoID
	colAssayID
	colEnvID
	colNote
	colPMID
	colAssignedBy
)

const (
	csvFirstDataRow             = 2
	filePerm        os.FileMode = 0o600
	dirPerm         os.FileMode = 0o755
	summaryTemplate             = "rows={{len .Resolved}} created={{len .Created}} out={{.Options.Out}}"
)

var (
	positive   = regexp.MustCompile("^0*[1-9][0-9]*$")
	nonblank   = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	validEmail = F.Flow2(
		E.Eitherize1(mail.ParseAddress),
		E.IsRight[error, *mail.Address],
	)
	liveState = E.FromError(contextError)

	requiredOptions = F.Pipe5(
		F.Flow2(stateInput.Get, nonblank),
		P.And(F.Flow2(stateOut.Get, nonblank)),
		P.And(F.Flow2(stateHost.Get, nonblank)),
		P.And(F.Flow2(statePort.Get, nonblank)),
		P.And(F.Flow2(stateDepositor.Get, nonblank)),
		P.And(F.Flow2(stateSpecies.Get, nonblank)),
	)
	validDepositor = F.Flow2(stateDepositor.Get, validEmail)

	recordHeader = []string{
		"strain_id", "descriptor", "pheno_id", "assay_id", "env_id",
		"note", "pmid", "assigned_by",
	}
	headerEq          = A.StrictEquals[string]()
	isRecordHeader    = F.Pipe1(recordHeader, EQ.Equals(headerEq))
	blankStrainID     = F.Flow2(recordL.StrainID.Get, Str.IsEmpty)
	nonblankDesc      = F.Flow2(recordL.Descriptor.Get, nonblank)
	validRecordPMID   = F.Flow2(recordL.PMID.Get, positive.MatchString)
	validRecordAuthor = F.Flow2(recordL.AssignedBy.Get, validEmail)
)

func contextError(s State) error { return stateL.Context.Get(s).Err() }

func sameCleanPath(a, b string) bool {
	return predord.StringEq.Equals(filepath.Clean(a), filepath.Clean(b))
}

func distinctPaths(s State) bool {
	return F.Pipe1(
		stateOut.Get(s),
		P.Not(F.Bind1st(sameCleanPath, stateInput.Get(s))),
	)
}

// Valid checks options before any file or network access.
func Valid(s State) E.Either[error, State] {
	return F.Pipe5(
		s,
		E.FromPredicate(requiredOptions, F.Constant1[State](errSpec)),
		E.Chain(E.FromPredicate(validSource, F.Constant1[State](errBadSource))),
		E.Chain(E.FromPredicate(validS3IfBucket, F.Constant1[State](errS3Spec))),
		E.Chain(E.FromPredicate(validDepositor, F.Constant1[State](errBadDepositor))),
		E.Chain(E.FromPredicate(distinctPaths, F.Constant1[State](errSamePath))),
	)
}

func cellAt(cells []string, i int) string {
	return F.Pipe2(cells, A.Lookup[string](i), O.GetOrElse(F.Constant("")))
}

func decodeCSV(data []byte) E.Either[error, [][]string] {
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	return E.TryCatchError(rows, err)
}

func encodeCSV(rows [][]string) E.Either[error, []byte] {
	var buf bytes.Buffer
	err := csv.NewWriter(&buf).WriteAll(rows)
	return E.TryCatchError(buf.Bytes(), err)
}

func decodeHeader(cells []string) E.Either[error, []string] {
	return F.Pipe1(
		cells,
		E.FromPredicate(isRecordHeader, F.Constant1[[]string](errBadHeader)),
	)
}

func toRecord(cols []string) Record {
	return F.Pipe8(
		Record{},
		recordL.StrainID.Set(cellAt(cols, colStrainID)),
		recordL.Descriptor.Set(cellAt(cols, colDescriptor)),
		recordL.PhenoID.Set(cellAt(cols, colPhenoID)),
		recordL.AssayID.Set(cellAt(cols, colAssayID)),
		recordL.EnvID.Set(cellAt(cols, colEnvID)),
		recordL.Note.Set(cellAt(cols, colNote)),
		recordL.PMID.Set(cellAt(cols, colPMID)),
		recordL.AssignedBy.Set(cellAt(cols, colAssignedBy)),
	)
}

func rowHasStrainErr(line int, r Record) error {
	return fmt.Errorf("row %d: strain_id must be empty, got %q", line, recordL.StrainID.Get(r))
}

func rowMissingDescErr(line int, _ Record) error {
	return fmt.Errorf("row %d: missing descriptor", line)
}

func rowBadPMIDErr(line int, r Record) error {
	return fmt.Errorf("row %d: invalid pmid %q", line, recordL.PMID.Get(r))
}

func rowBadAuthorErr(line int, r Record) error {
	return fmt.Errorf("row %d: invalid assigned_by %q", line, recordL.AssignedBy.Get(r))
}

func validateRow(idx int, cols []string) E.Either[error, Record] {
	line := idx + csvFirstDataRow
	return F.Pipe5(
		cols,
		toRecord,
		E.FromPredicate(blankStrainID, F.Bind1st(rowHasStrainErr, line)),
		E.Chain(E.FromPredicate(nonblankDesc, F.Bind1st(rowMissingDescErr, line))),
		E.Chain(E.FromPredicate(validRecordPMID, F.Bind1st(rowBadPMIDErr, line))),
		E.Chain(E.FromPredicate(validRecordAuthor, F.Bind1st(rowBadAuthorErr, line))),
	)
}

func parseDataRows(rows [][]string, _ []string) E.Either[error, []Record] {
	return F.Pipe3(
		rows,
		A.SliceRight[[]string](1),
		E.FromPredicate(predarrays.IsNonEmpty[[]string](), F.Constant1[[][]string](errEmptyInput)),
		E.Chain(E.TraverseArrayWithIndex(validateRow)),
	)
}

func parseCSVRows(rows [][]string) E.Either[error, []Record] {
	return F.Pipe4(
		rows,
		A.Head[[]string],
		E.FromOption[[]string](F.Constant(errNoHeader)),
		E.Chain(decodeHeader),
		E.Chain(F.Bind1st(parseDataRows, rows)),
	)
}

func inputReadError(path string, err error) error {
	return fmt.Errorf("input %s: %w", path, err)
}

func readFolderBytes(s State) IOE.IOEither[error, []byte] {
	return IOEF.ReadFile(stateInput.Get(s))
}

// ReadInput checks the context, reads the input CSV from folder or S3/MinIO,
// validates header and rows, and returns the parsed records.
func ReadInput(s State) IOE.IOEither[error, []Record] {
	src := stateInput.Get(s)
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(isBucketSource, P.Fold(readFolderBytes, readS3Bytes))),
		IOE.ChainEitherK(F.Flow2(decodeCSV, E.Chain(parseCSVRows))),
		IOE.MapLeft[[]Record](F.Bind1st(inputReadError, src)),
	)
}

func recordFields(r Record) []string {
	return []string{
		recordL.StrainID.Get(r),
		recordL.Descriptor.Get(r),
		recordL.PhenoID.Get(r),
		recordL.AssayID.Get(r),
		recordL.EnvID.Get(r),
		recordL.Note.Get(r),
		recordL.PMID.Get(r),
		recordL.AssignedBy.Get(r),
	}
}

func recordRows(records []Record) [][]string {
	return F.Pipe2(records, A.Map(recordFields), A.Prepend(recordHeader))
}

func writeFolderBytes(s State, data []byte) IOE.IOEither[error, []byte] {
	out := stateOut.Get(s)
	return F.Pipe3(
		data,
		IOE.Of[error, []byte],
		IOE.ChainFirst(F.Constant1[[]byte](IOEF.MkdirAll(filepath.Dir(out), dirPerm))),
		IOE.Chain(IOEF.WriteFile(out, filePerm)),
	)
}

func writeTargetBytes(s State, data []byte) IOE.IOEither[error, []byte] {
	return F.Pipe1(
		s,
		F.Pipe1(
			isBucketSource,
			P.Fold(F.Bind2nd(writeFolderBytes, data), F.Bind2nd(writeS3Bytes, data)),
		),
	)
}

func writeResolvedCSV(s State) IOE.IOEither[error, []byte] {
	return F.Pipe4(
		s,
		stateL.Resolved.Get,
		recordRows,
		IOE.Of[error, [][]string],
		IOE.ChainEitherK(encodeCSV),
	)
}

// Publish checks the context and writes the resolved CSV to the local folder
// or to S3/MinIO according to --input-source.
func Publish(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.ChainFirst(F.Flow2(writeResolvedCSV, IOE.Chain(F.Bind1st(writeTargetBytes, s)))),
	)
}

// PrintSummary prints one summary line and returns the state.
func PrintSummary(s State) IO.IO[State] {
	return F.Pipe1(s, IO.PrintGo[State](summaryTemplate))
}
```

### internal/phenoannotation/strain/group.go

```go
package strain

import (
	"fmt"
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	PR "github.com/IBM/fp-go/v2/pair"
	R "github.com/IBM/fp-go/v2/record"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

func conflictingCuratorErr(desc string, curators []string) error {
	return fmt.Errorf(
		"descriptor %q has conflicting assigned_by values: %s",
		desc,
		strings.Join(curators, ", "),
	)
}

func missingCreatedErr(desc string) error {
	return fmt.Errorf("missing created strain ID for descriptor %q", desc)
}

func specFromMatching(desc string, matching []Record) E.Either[error, Spec] {
	return F.Pipe5(
		matching,
		A.Map(recordL.AssignedBy.Get),
		A.Uniq(F.Identity[string]),
		E.FromPredicate(
			predarrays.LenEq[string](1),
			F.Bind1st(conflictingCuratorErr, desc),
		),
		E.Chain(F.Flow2(
			A.Head[string],
			E.FromOption[string](F.Constant(errEmptyInput)),
		)),
		E.Map[error](F.Flow2(
			specL.CreatedBy.Set,
			En.Read(F.Pipe2(
				Spec{},
				specL.Descriptor.Set(desc),
				specL.Publications.Set(F.Pipe2(
					matching,
					A.Map(recordL.PMID.Get),
					A.Uniq(F.Identity[string]),
				)),
			)),
		)),
	)
}

func specForDescriptor(rows []Record, desc string) E.Either[error, Spec] {
	return F.Pipe2(
		rows,
		A.Filter(F.Flow2(recordL.Descriptor.Get, F.Bind1st(predord.StringEq.Equals, desc))),
		F.Bind1st(specFromMatching, desc),
	)
}

func buildSpecsFromRows(rows []Record) E.Either[error, []Spec] {
	return F.Pipe3(
		rows,
		A.Map(recordL.Descriptor.Get),
		A.Uniq(F.Identity[string]),
		E.TraverseArray(F.Bind1st(specForDescriptor, rows)),
	)
}

// BuildSpecs deduplicates parsed rows by exact descriptor in first-occurrence
// order, collects unique PMIDs, and rejects conflicting curators.
func BuildSpecs(s State) E.Either[error, State] {
	return F.Pipe2(
		s,
		E.Of[error, State],
		E.Bind(stateL.Specs.Set, F.Flow2(stateL.Rows.Get, buildSpecsFromRows)),
	)
}

func createdEntry(c Created) PR.Pair[string, string] {
	return PR.MakePair(createdL.Descriptor.Get(c), createdL.StrainID.Get(c))
}

func applyStrainID(index R.Record[string, string], r Record) E.Either[error, Record] {
	desc := recordL.Descriptor.Get(r)
	return F.Pipe3(
		index,
		R.Lookup[string](desc),
		E.FromOption[string](F.Constant(missingCreatedErr(desc))),
		E.Map[error](F.Flow2(recordL.StrainID.Set, En.Read(r))),
	)
}

func resolveStateRows(s State) E.Either[error, []Record] {
	index := F.Pipe2(
		stateL.Created.Get(s),
		A.Map(createdEntry),
		R.FromEntries[string, string],
	)
	return F.Pipe1(stateL.Rows.Get(s), E.TraverseArray(F.Bind1st(applyStrainID, index)))
}

// ResolveRows fills strain_id on every input row in original order.
func ResolveRows(s State) E.Either[error, State] {
	return F.Pipe2(
		s,
		E.Of[error, State],
		E.Bind(stateL.Resolved.Set, resolveStateRows),
	)
}
```

### internal/phenoannotation/strain/client.go

```go
package strain

import (
	"context"
	"fmt"
	"net"
	"regexp"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const strainResourceType = "strain"

var dbsID = regexp.MustCompile("^DBS[0-9]{7}$")

func dialError(target string, err error) error {
	return fmt.Errorf("connect stock gRPC %s: %w", target, err)
}

// Dial lazily opens a gRPC connection to the configured stock service.
func Dial(s State) IOE.IOEither[error, *grpc.ClientConn] {
	target := net.JoinHostPort(stateHost.Get(s), statePort.Get(s))
	return F.Pipe1(
		IOE.TryCatchError(func() (*grpc.ClientConn, error) {
			return grpc.NewClient(
				target,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			)
		}),
		IOE.MapLeft[*grpc.ClientConn](F.Bind1st(dialError, target)),
	)
}

func newStrainRequest(opts Options, spec Spec) *pb.NewStrain {
	attrs := new(pb.NewStrainAttributes)
	attrs.CreatedBy = specL.CreatedBy.Get(spec)
	attrs.UpdatedBy = specL.CreatedBy.Get(spec)
	attrs.Depositor = optionsL.Depositor.Get(opts)
	attrs.Label = specL.Descriptor.Get(spec)
	attrs.Species = optionsL.Species.Get(opts)
	attrs.Publications = specL.Publications.Get(spec)
	attrs.DictyStrainProperty = optionsL.StrainProperty.Get(opts)

	data := new(pb.NewStrain_Data)
	data.Type = strainResourceType
	data.Attributes = attrs

	req := new(pb.NewStrain)
	req.Data = data
	return req
}

func callCreateStrain(
	ctx context.Context,
	client pb.StockServiceClient,
	req *pb.NewStrain,
) IOE.IOEither[error, *pb.Strain] {
	return IOE.TryCatchError(func() (*pb.Strain, error) {
		return client.CreateStrain(ctx, req)
	})
}

func badResponseError(got string) error {
	return fmt.Errorf("%w: got %q", errBadResponse, got)
}

func validateStrainID(resp *pb.Strain) E.Either[error, string] {
	return F.Pipe3(
		resp,
		(*pb.Strain).GetData,
		(*pb.Strain_Data).GetId,
		E.FromPredicate(dbsID.MatchString, badResponseError),
	)
}

func createSpecError(desc string, err error) error {
	return fmt.Errorf("create strain %q: %w", desc, err)
}

func toCreated(desc, id string) Created {
	return F.Pipe2(
		Created{},
		createdL.Descriptor.Set(desc),
		createdL.StrainID.Set(id),
	)
}

func (s State) createOne(spec Spec) IOE.IOEither[error, Created] {
	desc := specL.Descriptor.Get(spec)
	return F.Pipe6(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](callCreateStrain(
			stateL.Context.Get(s),
			stateL.Client.Get(s),
			newStrainRequest(stateL.Options.Get(s), spec),
		))),
		IOE.ChainEitherK(validateStrainID),
		IOE.Map[error](F.Bind1st(toCreated, desc)),
		IOE.MapLeft[Created](F.Bind1st(createSpecError, desc)),
	)
}

// CreateStrains creates each deduplicated strain sequentially in order.
func CreateStrains(s State) IOE.IOEither[error, []Created] {
	return F.Pipe2(
		s,
		stateL.Specs.Get,
		IOE.TraverseArraySeq(s.createOne),
	)
}

func (s State) createWithConn(conn *grpc.ClientConn) IOE.IOEither[error, []Created] {
	return F.Pipe2(
		s,
		stateL.Client.Set(pb.NewStockServiceClient(conn)),
		CreateStrains,
	)
}

// CreateWithDial opens a managed gRPC connection, creates all deduplicated
// strains sequentially, and closes the connection with IOEF.Close.
func CreateWithDial(s State) IOE.IOEither[error, []Created] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](F.Pipe1(
			s.createWithConn,
			IOE.WithResource[[]Created](Dial(s), IOEF.Close[*grpc.ClientConn]),
		))),
	)
}
```

### internal/phenoannotation/strain/strain_test.go

```go
package strain

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	E "github.com/IBM/fp-go/v2/either"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
)

const (
	testDepositor = "dictystocks@northwestern.edu"
	testSpecies   = "Dictyostelium discoideum"
	testCuratorA  = "robert-dodson@northwestern.edu"
	testCuratorB  = "pfey@northwestern.edu"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func force[A any](ioe IOE.IOEither[error, A]) (A, error) { return E.UnwrapError(ioe()) }

func writeCSVFixture(t *testing.T, path string, rows [][]string) {
	t.Helper()
	f, err := os.Create(path)
	check(t, err)
	check(t, csv.NewWriter(f).WriteAll(rows))
	check(t, f.Close())
}

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()
	f, err := os.Open(path)
	check(t, err)
	records, err := csv.NewReader(f).ReadAll()
	check(t, err)
	check(t, f.Close())
	return records
}

func baseState(input, out string) State {
	var s State
	s.Context = context.Background()
	s.Options.Input = input
	s.Options.Out = out
	s.Options.InputSource = sourceFolder
	s.Options.StockHost = "127.0.0.1"
	s.Options.StockPort = "9560"
	s.Options.Depositor = testDepositor
	s.Options.Species = testSpecies
	return s
}

type stubObjectStore struct {
	objects map[string][]byte
	putKeys []string
}

func (s *stubObjectStore) GetObject(bucket, key string) ([]byte, error) {
	data, ok := s.objects[bucket+"/"+key]
	if !ok {
		return nil, fmt.Errorf("missing object %s/%s", bucket, key)
	}
	return data, nil
}

func (s *stubObjectStore) PutObject(bucket, key string, data []byte) error {
	s.objects[bucket+"/"+key] = slices.Clone(data)
	s.putKeys = append(s.putKeys, bucket+"/"+key)
	return nil
}

type stubStockClient struct {
	pb.StockServiceClient
	mu       sync.Mutex
	requests []*pb.NewStrain
	handler  func(ctx context.Context, req *pb.NewStrain, call int) (*pb.Strain, error)
}

func (c *stubStockClient) CreateStrain(
	ctx context.Context,
	in *pb.NewStrain,
	_ ...grpc.CallOption,
) (*pb.Strain, error) {
	c.mu.Lock()
	call := len(c.requests) + 1
	c.requests = append(c.requests, in)
	fn := c.handler
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, in, call)
	}
	return &pb.Strain{
		Data: &pb.Strain_Data{
			Type: strainResourceType,
			Id:   fmt.Sprintf("DBS%07d", call),
		},
	}, nil
}

type fakeStockServer struct {
	pb.UnimplementedStockServiceServer
	mu       sync.Mutex
	requests []*pb.NewStrain
	failOn   int
}

func (s *fakeStockServer) CreateStrain(
	_ context.Context,
	in *pb.NewStrain,
) (*pb.Strain, error) {
	if err := in.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	call := len(s.requests) + 1
	s.requests = append(s.requests, in)
	if s.failOn > 0 && call == s.failOn {
		return nil, status.Error(codes.Internal, "injected create failure")
	}
	return &pb.Strain{
		Data: &pb.Strain_Data{
			Type: strainResourceType,
			Id:   fmt.Sprintf("DBS%07d", call),
		},
	}, nil
}

type connCloseTracker struct {
	once   sync.Once
	closed chan struct{}
}

func newConnCloseTracker() *connCloseTracker {
	return &connCloseTracker{closed: make(chan struct{})}
}

func (*connCloseTracker) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}

func (*connCloseTracker) HandleRPC(context.Context, stats.RPCStats) {}

func (*connCloseTracker) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

func (c *connCloseTracker) HandleConn(_ context.Context, s stats.ConnStats) {
	if _, ok := s.(*stats.ConnEnd); ok {
		c.once.Do(func() { close(c.closed) })
	}
}

func startFakeGRPCServer(
	t *testing.T,
	srv *fakeStockServer,
	opts ...grpc.ServerOption,
) (string, string) {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	check(t, err)
	gs := grpc.NewServer(opts...)
	pb.RegisterStockServiceServer(gs, srv)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gs.Serve(lis)
	}()
	t.Cleanup(func() {
		gs.Stop()
		<-done
	})
	host, port, err := net.SplitHostPort(lis.Addr().String())
	check(t, err)
	return host, port
}

func buildBinary(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "phenoannotation")
	out, err := exec.Command("go", "build", "-o", bin, "../../../cmd/phenoannotation").
		CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	return bin
}

func invokeEnv(t *testing.T, env []string, bin string, want int, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	buf, err := cmd.CombinedOutput()
	code := 0
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exit.ExitCode()
	} else {
		check(t, err)
	}
	if code != want {
		t.Fatalf("exit=%d want=%d: %s", code, want, buf)
	}
	return string(buf)
}

func TestCSVColumns(t *testing.T) {
	if len(recordHeader) != len(recordFields(Record{})) {
		t.Fatal("record header and fields differ")
	}
}

func TestValidOptions(t *testing.T) {
	ok := baseState("in.csv", "out.csv")
	if E.IsLeft(Valid(ok)) {
		t.Fatal("valid options rejected")
	}
	for i, s := range []State{
		stateInput.Set("  ")(ok),
		stateOut.Set("")(ok),
		stateHost.Set("\t")(ok),
		statePort.Set(" ")(ok),
		stateDepositor.Set("")(ok),
		stateSpecies.Set("   ")(ok),
	} {
		if _, err := E.UnwrapError(Valid(s)); !errors.Is(err, errSpec) {
			t.Fatalf("case %d: got %v want %v", i, err, errSpec)
		}
	}
	if _, err := E.UnwrapError(Valid(stateDepositor.Set("bad")(ok))); !errors.Is(
		err,
		errBadDepositor,
	) {
		t.Fatalf("bad depositor: got %v", err)
	}
	if _, err := E.UnwrapError(Valid(stateOut.Set("./in.csv")(ok))); !errors.Is(err, errSamePath) {
		t.Fatalf("same path: got %v", err)
	}
	if _, err := E.UnwrapError(Valid(stateInputSource.Set("ftp")(ok))); !errors.Is(
		err,
		errBadSource,
	) {
		t.Fatalf("bad source: got %v", err)
	}
	if _, err := E.UnwrapError(Valid(stateInputSource.Set(sourceBucket)(ok))); !errors.Is(
		err,
		errS3Spec,
	) {
		t.Fatalf("missing S3 options in bucket mode: got %v", err)
	}
}

func TestBucketModeReadAndPublish(t *testing.T) {
	store := &stubObjectStore{
		objects: map[string][]byte{
			"dictybase/import/data/phenoannotation/new-strain.csv": []byte(
				strings.Join(recordHeader, ",") +
					"\n,wasA-,DDPHENO:0000151,,,,37010470," + testCuratorA + "\n",
			),
		},
	}
	st := baseState("new-strain.csv", "created-strain.csv")
	st.Options.InputSource = sourceBucket
	st.Options.S3Bucket = "dictybase"
	st.Options.S3BucketPath = "import/data/phenoannotation"
	st.Options.S3Server = "minio"
	st.Options.S3ServerPort = "9000"
	st.Options.AccessKey = "key"
	st.Options.SecretKey = "secret"
	st.Store = store

	_, err := E.UnwrapError(Valid(st))
	check(t, err)
	st, err = force(EnsureStore(st))
	check(t, err)
	rows, err := force(ReadInput(st))
	check(t, err)
	if len(rows) != 1 || rows[0].Descriptor != "wasA-" {
		t.Fatalf("unexpected bucket rows: %+v", rows)
	}
	st.Rows = rows
	st.Created = []Created{{Descriptor: "wasA-", StrainID: "DBS0000001"}}
	st, err = E.UnwrapError(ResolveRows(st))
	check(t, err)
	_, err = force(Publish(st))
	check(t, err)

	wantKey := "dictybase/import/data/phenoannotation/created-strain.csv"
	if !slices.Equal(store.putKeys, []string{wantKey}) {
		t.Fatalf("putKeys = %v, want [%s]", store.putKeys, wantKey)
	}
	if !strings.Contains(string(store.objects[wantKey]), "DBS0000001,wasA-") {
		t.Fatalf("unexpected S3 output: %q", string(store.objects[wantKey]))
	}
}

func TestReadInputValidation(t *testing.T) {
	dir := t.TempDir()
	hdr := strings.Join(recordHeader, ",")
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{"empty file", "", errNoHeader.Error()},
		{"wrong header", "a,b,c\n1,2,3\n", errBadHeader.Error()},
		{"no data rows", hdr + "\n", errEmptyInput.Error()},
		{"wrong column count", hdr + "\n,wasA-,DDPHENO:0000001\n", "wrong number of fields"},
		{
			"non-empty strain_id",
			hdr + "\nDBS0000001,wasA-,DDPHENO:0000001,,,,37010470," + testCuratorA + "\n",
			"row 2: strain_id must be empty",
		},
		{
			"blank descriptor",
			hdr + "\n,   ,DDPHENO:0000001,,,,37010470," + testCuratorA + "\n",
			"row 2: missing descriptor",
		},
		{
			"invalid pmid",
			hdr + "\n,wasA-,DDPHENO:0000001,,,,0," + testCuratorA + "\n",
			"row 2: invalid pmid",
		},
		{
			"invalid curator",
			hdr + "\n,wasA-,DDPHENO:0000001,,,,37010470,not-email\n",
			"row 2: invalid assigned_by",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".csv")
			check(t, os.WriteFile(path, []byte(tc.content), 0o600))
			_, err := force(ReadInput(baseState(path, filepath.Join(dir, "out.csv"))))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestBuildSpecsAndResolveRows(t *testing.T) {
	rows := []Record{
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorA},
		{Descriptor: "wasA-", PMID: "37010470", AssignedBy: testCuratorB},
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorA},
		{Descriptor: "cpnC-", PMID: "99999999", AssignedBy: testCuratorA},
	}
	st, err := E.UnwrapError(BuildSpecs(stateL.Rows.Set(rows)(baseState("in.csv", "out.csv"))))
	check(t, err)
	if len(st.Specs) != 2 ||
		st.Specs[0].Descriptor != "cpnC-" ||
		!slices.Equal(st.Specs[0].Publications, []string{"38378453", "99999999"}) ||
		st.Specs[1].Descriptor != "wasA-" {
		t.Fatalf("unexpected specs: %+v", st.Specs)
	}
	st.Created = []Created{
		{Descriptor: "cpnC-", StrainID: "DBS0000001"},
		{Descriptor: "wasA-", StrainID: "DBS0000002"},
	}
	st, err = E.UnwrapError(ResolveRows(st))
	check(t, err)
	want := []string{"DBS0000001", "DBS0000002", "DBS0000001", "DBS0000001"}
	for i, w := range want {
		if st.Resolved[i].StrainID != w {
			t.Fatalf("row %d: got %q want %q", i, st.Resolved[i].StrainID, w)
		}
	}

	conflict := []Record{
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorA},
		{Descriptor: "cpnC-", PMID: "38378453", AssignedBy: testCuratorB},
	}
	_, err = E.UnwrapError(BuildSpecs(stateL.Rows.Set(conflict)(baseState("in.csv", "out.csv"))))
	if err == nil || !strings.Contains(err.Error(), "conflicting assigned_by") {
		t.Fatalf("expected conflicting curator error, got %v", err)
	}
}

func TestNewStrainRequestAndValidation(t *testing.T) {
	opts := Options{
		Depositor:      testDepositor,
		Species:        testSpecies,
		StrainProperty: "REMI-seq",
	}
	spec := Spec{
		Descriptor:   "[act15]:GFP:trafE(1-19,44-445)",
		CreatedBy:    testCuratorA,
		Publications: []string{"37070811", "12345678"},
	}
	req := newStrainRequest(opts, spec)
	check(t, req.Validate())
	attrs := req.GetData().GetAttributes()
	if req.GetData().GetType() != strainResourceType ||
		attrs.GetCreatedBy() != testCuratorA ||
		attrs.GetUpdatedBy() != testCuratorA ||
		attrs.GetDepositor() != testDepositor ||
		attrs.GetLabel() != spec.Descriptor ||
		attrs.GetSpecies() != testSpecies ||
		!slices.Equal(attrs.GetPublications(), spec.Publications) ||
		attrs.GetDictyStrainProperty() != "REMI-seq" {
		t.Fatalf("unexpected request: %+v", req)
	}
}

func TestCreateStrainsErrorsAndCancellation(t *testing.T) {
	for i, resp := range []*pb.Strain{
		nil,
		{},
		{Data: &pb.Strain_Data{Id: ""}},
		{Data: &pb.Strain_Data{Id: "INVALID"}},
	} {
		st := baseState("in.csv", "out.csv")
		st.Client = &stubStockClient{
			handler: func(_ context.Context, _ *pb.NewStrain, _ int) (*pb.Strain, error) {
				return resp, nil
			},
		}
		st.Specs = []Spec{
			{Descriptor: "wasA-", CreatedBy: testCuratorA, Publications: []string{"1"}},
		}
		if _, err := force(CreateStrains(st)); !errors.Is(err, errBadResponse) {
			t.Fatalf("case %d: got %v want %v", i, err, errBadResponse)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	client := &stubStockClient{
		handler: func(_ context.Context, _ *pb.NewStrain, call int) (*pb.Strain, error) {
			if call == 1 {
				cancel()
			}
			return &pb.Strain{Data: &pb.Strain_Data{Id: fmt.Sprintf("DBS%07d", call)}}, nil
		},
	}
	st := baseState("in.csv", "out.csv")
	st.Context = ctx
	st.Client = client
	st.Specs = []Spec{
		{Descriptor: "first-", CreatedBy: testCuratorA, Publications: []string{"1"}},
		{Descriptor: "second-", CreatedBy: testCuratorA, Publications: []string{"2"}},
	}
	if _, err := force(CreateStrains(st)); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v want context.Canceled", err)
	}
	if len(client.requests) != 1 {
		t.Fatalf("expected stop after 1 RPC on cancel, got %d", len(client.requests))
	}
}

func TestCreateWithDialClosesConn(t *testing.T) {
	tracker := newConnCloseTracker()
	srv := &fakeStockServer{}
	host, port := startFakeGRPCServer(t, srv, grpc.StatsHandler(tracker))

	st := baseState("in.csv", "out.csv")
	st.Options.StockHost = host
	st.Options.StockPort = port
	st.Specs = []Spec{
		{Descriptor: "wasA-", CreatedBy: testCuratorA, Publications: []string{"37010470"}},
	}
	created, err := force(CreateWithDial(st))
	check(t, err)
	if len(created) != 1 || created[0].StrainID != "DBS0000001" {
		t.Fatalf("unexpected created: %+v", created)
	}
	select {
	case <-tracker.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("gRPC connection was not closed after CreateWithDial")
	}
}

func TestProcess(t *testing.T) {
	dir := t.TempDir()
	bin := buildBinary(t, dir)
	srv := &fakeStockServer{}
	host, port := startFakeGRPCServer(t, srv)

	inPath := filepath.Join(dir, "new-strain.csv")
	outPath := filepath.Join(dir, "out", "created-strain.csv")
	writeCSVFixture(t, inPath, [][]string{
		recordHeader,
		{
			"",
			"cpnC-",
			"DDPHENO:0000149",
			"DDASSAY:0000007",
			"DDENVIR:0000002",
			"note 1",
			"38378453",
			testCuratorA,
		},
		{
			"",
			"[act15]:GFP:trafE(1-19,44-445)",
			"DDPHENO:0001393",
			"DDASSAY:0000041",
			"",
			"note 2",
			"37070811",
			testCuratorA,
		},
		{"", "cpnC-", "DDPHENO:0000483", "", "DDENVIR:0000026", "note 3", "38378453", testCuratorA},
	})
	orig, err := os.ReadFile(inPath)
	check(t, err)

	msg := invokeEnv(
		t,
		[]string{"STOCK_API_SERVICE_HOST=" + host, "STOCK_API_SERVICE_PORT=" + port},
		bin,
		0,
		"create-strains",
		"--input", inPath,
		"--out", outPath,
	)
	if !strings.Contains(msg, "rows=3 created=2 out="+outPath) {
		t.Fatalf("unexpected summary: %q", msg)
	}
	after, err := os.ReadFile(inPath)
	check(t, err)
	if !slices.Equal(orig, after) {
		t.Fatal("input CSV was modified")
	}
	got := readCSV(t, outPath)
	if len(got) != 4 || !slices.Equal(got[0], recordHeader) ||
		got[1][0] != "DBS0000001" || got[2][0] != "DBS0000002" || got[3][0] != "DBS0000001" {
		t.Fatalf("unexpected resolved CSV: %v", got)
	}
	if len(srv.requests) != 2 {
		t.Fatalf("expected 2 CreateStrain RPCs, got %d", len(srv.requests))
	}

	failSrv := &fakeStockServer{failOn: 2}
	fHost, fPort := startFakeGRPCServer(t, failSrv)
	failOut := filepath.Join(dir, "fail-out.csv")
	invokeEnv(
		t,
		nil,
		bin,
		1,
		"create-strains",
		"--input", inPath,
		"--out", failOut,
		"--stock-grpc-host", fHost,
		"--stock-grpc-port", fPort,
	)
	if _, statErr := os.Stat(failOut); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("output must not be written on RPC failure: %v", statErr)
	}
}
```

### internal/phenoannotation/cli/create_strains.go

```go
package cli

import (
	"context"

	E "github.com/IBM/fp-go/v2/either"
	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	ioeutils "github.com/dictyBase/fp-go-loom/ioeitherutils"
	cli "github.com/urfave/cli/v3"

	"github.com/dictyBase/modware-import/internal/phenoannotation/strain"
)

var (
	strainStateL   = strain.MakeStateLenses()
	strainOptionsL = strain.MakeOptionsLenses()
)

func toStrainOptions(c *cli.Command) strain.Options {
	return En.Reduce([]En.Endomorphism[strain.Options]{
		strainOptionsL.Input.Set(c.String("input")),
		strainOptionsL.Out.Set(c.String("out")),
		strainOptionsL.InputSource.Set(c.String("input-source")),
		strainOptionsL.S3Bucket.Set(c.String("s3-bucket")),
		strainOptionsL.S3BucketPath.Set(c.String("s3-bucket-path")),
		strainOptionsL.S3Server.Set(c.String("s3-server")),
		strainOptionsL.S3ServerPort.Set(c.String("s3-server-port")),
		strainOptionsL.AccessKey.Set(c.String("access-key")),
		strainOptionsL.SecretKey.Set(c.String("secret-key")),
		strainOptionsL.StockHost.Set(c.String("stock-grpc-host")),
		strainOptionsL.StockPort.Set(c.String("stock-grpc-port")),
		strainOptionsL.Depositor.Set(c.String("depositor")),
		strainOptionsL.Species.Set(c.String("species")),
		strainOptionsL.StrainProperty.Set(c.String("strain-property")),
	})
}

// RunCreateStrains is the action of the create-strains subcommand. It
// validates options, initializes S3/MinIO when in bucket mode, reads and
// deduplicates new-strain.csv, creates unique strains via stock gRPC, resolves
// every row, publishes the resolved CSV, and prints the summary.
func RunCreateStrains(ctx context.Context, c *cli.Command) error {
	return F.Pipe13(
		strain.State{},
		IOE.Of[error, strain.State],
		IOE.LetTo[error](strainStateL.Context.Set, ctx),
		IOE.LetTo[error](strainStateL.Options.Set, toStrainOptions(c)),
		IOE.ChainEitherK(strain.Valid),
		IOE.Chain(strain.EnsureStore),
		IOE.Bind(strainStateL.Rows.Set, strain.ReadInput),
		IOE.ChainEitherK(strain.BuildSpecs),
		IOE.Bind(strainStateL.Created.Set, strain.CreateWithDial),
		IOE.ChainEitherK(strain.ResolveRows),
		IOE.Chain(strain.Publish),
		IOE.ChainFirstIOK[error](strain.PrintSummary),
		ioeutils.ToEither[error, strain.State],
		E.ToError[strain.State],
	)
}
```

### internal/phenoannotation/cli/create_strains_test.go

```go
package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cli "github.com/urfave/cli/v3"
)

func TestCreateStrainsCancelledRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "new-strain.csv")
	out := filepath.Join(dir, "created-strain.csv")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := &cli.Command{
		Name:   "create-strains",
		Action: RunCreateStrains,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "input"},
			&cli.StringFlag{Name: "out"},
			&cli.StringFlag{Name: "input-source", Value: "folder"},
			&cli.StringFlag{Name: "s3-bucket"},
			&cli.StringFlag{Name: "s3-bucket-path"},
			&cli.StringFlag{Name: "s3-server"},
			&cli.StringFlag{Name: "s3-server-port"},
			&cli.StringFlag{Name: "access-key"},
			&cli.StringFlag{Name: "secret-key"},
			&cli.StringFlag{Name: "stock-grpc-host"},
			&cli.StringFlag{Name: "stock-grpc-port"},
			&cli.StringFlag{Name: "depositor", Value: "dictystocks@northwestern.edu"},
			&cli.StringFlag{Name: "species", Value: "Dictyostelium discoideum"},
			&cli.StringFlag{Name: "strain-property"},
		},
	}
	err := cmd.Run(ctx, []string{
		"create-strains",
		"--input", in,
		"--out", out,
		"--stock-grpc-host", "127.0.0.1",
		"--stock-grpc-port", "9560",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(out); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal(statErr)
	}
}
```

### internal/phenoannotation/cli/gates_test.go

```go
package cli

import (
	"strings"
	"testing"

	"github.com/dictyBase/fp-go-loom/loomcheck"
	pc "github.com/dictyBase/fp-go-loom/pipelinecheck"
)

// roots lists the fp-go packages of the phenoannotation command. The
// cmd/phenoannotation main package is a plain urfave/cli definition and
// is not checked.
var roots = []string{".", "../normalize", "../strain"}

func isEntrypoint(name string) bool {
	return strings.HasPrefix(name, "run") || strings.HasPrefix(name, "Run")
}

// TestFunctionalGates runs every pipelinecheck rule and loomcheck on the
// phenoannotation packages. The checks are syntax only. A pass is not a proof.
func TestFunctionalGates(t *testing.T) {
	var cfg pc.Config
	cfg.Roots = roots
	cfg.IsEntrypoint = isEntrypoint
	cfg.RequirePointFreeSeed = true
	cfg.RequirePointFreeBranching = true
	cfg.RequireTrivialDelegate = true
	cfg.TerminalFunctions = []string{"Publish", "PrintSummary"}
	pc.Require(t, cfg)
	pc.RequireBareIf(t, cfg)
	pc.RequireNoIfErrInTryCatch(t, cfg)
	pc.RequireNoNonRawTryCatchCallback(t, cfg)
	pc.RequireSafePrintf(t, cfg)
	pc.RequireNoRedundantFold(t, cfg)
	pc.RequireNoHandRolledFileJoinInArrayMap(t, cfg)
	pc.RequireNoImperativeLoop(t, cfg)
	pc.RequireNoImperativeBranch(t, cfg)
	pc.RequireNoDirectApply(t, cfg)
	pc.RequireNoNewPipe(t, cfg)
	pc.RequireNoBoolExpr(t, cfg)
	pc.RequireNoPopulatedStruct(t, cfg)
	pc.RequireNoLocalPipeClosure(t, cfg)
	pc.RequireNoFlap(t, cfg)
	pc.RequireTerminalEffect(t, cfg)
	var lc loomcheck.Config
	lc.Roots = roots
	loomcheck.Require(t, lc)
}
```

### cmd/phenoannotation/main.go

```go
// Command phenoannotation prepares phenotype annotation batches.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/urfave/cli/v3"

	pheno "github.com/dictyBase/modware-import/internal/phenoannotation/cli"
)

func main() { //nolint:funlen
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	app := &cli.Command{
		Name:  "phenoannotation",
		Usage: "Phenotype annotation loading tools",
		Commands: []*cli.Command{
			{
				Name:   "normalize",
				Usage:  "Convert create workbooks into reviewable CSV files",
				Action: pheno.RunNormalize,
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:     "folder",
						Usage:    "Folder of create workbooks",
						Required: true,
					},
					&cli.StringFlag{
						Name:  "out",
						Usage: "New output directory",
						Value: "pheno_normalize",
					},
					&cli.StringFlag{
						Name:  "sheet",
						Usage: "Worksheet name (default: first worksheet)",
					},
				},
			},
			{
				Name:   "create-strains",
				Usage:  "Create new strains from normalized new-strain.csv and write resolved CSV",
				Action: pheno.RunCreateStrains,
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:  "input",
						Usage: "Input new-strain CSV path (local) or filename in bucket",
						Value: "pheno_normalize/new-strain.csv",
					},
					&cli.StringFlag{
						Name:  "out",
						Usage: "Output resolved CSV path (local) or filename in bucket",
						Value: "pheno_normalize/created-strain.csv",
					},
					&cli.StringFlag{
						Name:  "input-source",
						Usage: "Storage source for input and output CSV (folder or bucket)",
						Value: "folder",
					},
					&cli.StringFlag{
						Name:  "s3-bucket",
						Usage: "S3 bucket for input and output CSV files",
						Value: "dictybase",
					},
					&cli.StringFlag{
						Name:  "s3-bucket-path",
						Usage: "Path prefix inside S3 bucket",
						Value: "import/data/phenoannotation",
					},
					&cli.StringFlag{
						Name:    "s3-server",
						Usage:   "S3 server endpoint",
						Value:   "minio",
						Sources: cli.EnvVars("MINIO_SERVICE_HOST"),
					},
					&cli.StringFlag{
						Name:    "s3-server-port",
						Usage:   "S3 server port",
						Sources: cli.EnvVars("MINIO_SERVICE_PORT"),
					},
					&cli.StringFlag{
						Name:    "access-key",
						Usage:   "S3 access key",
						Sources: cli.EnvVars("user"),
					},
					&cli.StringFlag{
						Name:    "secret-key",
						Usage:   "S3 secret key",
						Sources: cli.EnvVars("pass"),
					},
					&cli.StringFlag{
						Name:     "stock-grpc-host",
						Usage:    "gRPC host address for stock service",
						Required: true,
						Sources:  cli.EnvVars("STOCK_API_SERVICE_HOST"),
					},
					&cli.StringFlag{
						Name:     "stock-grpc-port",
						Usage:    "gRPC port for stock service",
						Required: true,
						Sources:  cli.EnvVars("STOCK_API_SERVICE_PORT"),
					},
					&cli.StringFlag{
						Name:  "depositor",
						Usage: "Depositor email for created strains",
						Value: "dictystocks@northwestern.edu",
					},
					&cli.StringFlag{
						Name:  "species",
						Usage: "Species for created strains",
						Value: "Dictyostelium discoideum",
					},
					&cli.StringFlag{
						Name:  "strain-property",
						Usage: "Strain ontology property term (empty uses stock service default)",
					},
				},
			},
		},
	}
	err := app.Run(ctx, os.Args)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(pheno.ExitCode(err))
	}
}
```

## Verification record

Source inspection and extracted-code verification happened on 2026-12-04. The worktree `.worktrees/phenoannotation-create-strains` holds only this plan file and has no Go edits or commits.

- Source inspection confirmed `NewStrainAttributes.Validate()` in `go-genproto`, `StockService.CreateStrain` in `../modware-stock`, and `minio-go/v6` usage in `internal/datasource/s3/client.go`.
- Extracted-code verification copied all 11 Go blocks directly from this Markdown file into a temporary clone, ran `go generate ./internal/phenoannotation/strain`, and ran these gates:
  - `golangci-lint fmt --diff`: 0 diffs.
  - `golangci-lint run ./...` at the clone root: 0 issues.
  - `go test -race ./internal/phenoannotation/...`: 3 of 3 packages passed (31 tests, includes `TestFunctionalGates` for all 18 `pipelinecheck` rules and `loomcheck`).
  - `gopls check -severity=hint` on all non-generated Go files under `cmd/phenoannotation` and `internal/phenoannotation`: 0 diagnostics.
- Unverified gates left for implementation: root `go test -race ./...` across unrelated packages and full-repository `gopls` across unrelated packages.
- The verification did not contact a live `modware-stock` or MinIO service.

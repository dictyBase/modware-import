# Subcommand pattern

This document gives the rules for each subcommand of a command under `cmd/`.
The reference is the `create-strains` subcommand of `cmd/phenoannotation`.
Read this document before you add, change, or review a subcommand.

## Table of contents

- [Reference files](#reference-files)
- [Scope](#scope)
- [CLI definition](#cli-definition)
- [Lifecycle of a run](#lifecycle-of-a-run)
- [Domain package](#domain-package)
- [Input files](#input-files)
- [Verification](#verification)

## Reference files

- `cmd/phenoannotation/main.go`
- `internal/phenoannotation/cli/create_strains.go`
- `internal/phenoannotation/cli/flags.go`
- `internal/phenoannotation/cli/logger.go`
- `internal/phenoannotation/cli/strain_flags.go`
- `internal/phenoannotation/strain/`
- `internal/phenoannotation/cli/gates_test.go`

## Scope

The rules apply to the `urfave/cli/v3` commands that use fp-go.
The cobra commands under `internal/cli/` are imperative and are out of scope.
When a team writes a cobra command again with fp-go, the rules apply to it.

A rule with a "When" condition applies only to a subcommand with that condition.
All the other rules apply to each subcommand.

The `docs/adr/` folder records the reasons for rules 4 and 15.

## CLI definition

### Rule 1: Check each flag at the edge

The file `cmd/<tool>/main.go` is a plain `urfave/cli/v3` definition with struct literals.

- Give each string flag a `Validator`.
- For a string check, give a predicate `var` to `checkString`.
- For a parsed value or a map lookup, end an `Either` pipe with `E.ToError`.
- Put each default value in the flag `Value`.
- Set `Required: true` on each mandatory flag.
- Read all input from flags. Do not read positional arguments.

Refer to `flags.go` for the validators that all subcommands share.
Refer to `strain_flags.go` for the validators that only `create-strains` uses.

### Rule 2: Copy the flags into Options with lens setters

Use one lens setter for each flag.
Build the list of setters with `A.From` and apply them with `En.Reduce`.

```go
func toStrainOptions(c *cli.Command) strain.Options {
	return F.Pipe1(A.From(
		F.Pipe2("input", c.String, strainOptionsL.Input.Set),
		F.Pipe2("batch", c.String, strainOptionsL.Batch.Set),
	), En.Reduce[strain.Options])
}
```

## Lifecycle of a run

### Rule 3: Write RunX as one flat pipe

Write `RunX` as one `F.PipeN` with the steps in this sequence:

1. Start from `State{}`.
2. Set the context and the options with `IOE.LetTo`.
3. Copy the resources from the context into `State` with `IOE.ChainEitherK`.
4. Read and check the input.
5. Do the domain step.
6. Log the stats with `IOE.ChainFirstConsumer`.
7. Print the summary with `IOE.ChainFirstIOK(IO.PrintGo[State](template))`.
8. In bucket mode, upload the log file with `IOE.ChainFirst(State.UploadLog)`.
9. End with `ioeutils.ToEither` and `E.ToError`.

### Rule 4: Open outside resources in Before and close them in After

An outside resource is a logger, a log file, an object store, a gRPC connection, or an input stream.

- `BeforeX` opens each resource. It puts all the resources in one `Resources` struct on the context.
- Use a private key type for the context value, for example `connCtxKey`.
- `RunX` reads the `Resources` struct from the context. If the struct is missing, `RunX` returns an error.
- `AfterX` closes each resource. It joins the close errors with `errors.Join`.

The `urfave/cli/v3` library adds two constraints (`command_run.go`):

1. `Before` runs before the library checks the required flags. When a required flag is blank, `Before` must return the context without an error. The library then reports the missing flag. Refer to `hasGRPCFlags`.
2. When `Before` returns an error, `After` gets the old context without the `Resources` struct. Thus `Before` must close each resource that it opened before the failure. Use `IOE.OrElse` and `errors.Join`. Refer to `abortConnect`.

### Rule 5: When the subcommand calls gRPC services, keep the connections together

Put the connections and the service clients in one `Connections` struct.
`Connect` opens all the connections, and `Close` closes all of them.
`WithClients` copies the service clients into `State`.

### Rule 6: When the subcommand writes logs, build the logger from flags

Build the logger from the `--log-level`, `--log-format`, and `--log-file` flags.
The logger writes to stderr.
When `--log-file` has a value, the logger also writes to that file with mode `0o600`.
In folder mode, the log file must not be the input file.
The function `checkAlias` does this check with `os.SameFile`.
Refer to `setupLogger` in `logger.go`.
The function `setupLogger` returns a `logOutput` value that does not depend on a domain package.
Each subcommand copies the logger and the log file from `logOutput` into its `Resources` struct, for example `strainResources`.
In bucket mode, `RunX` uploads the log of a successful run to `<log-file-bucket-path>/<batch>/<command>-<batch>-<UTC time>.log`.
When the upload fails, the command fails.
Read the logger from `State` through a method that uses `slog.Default` when the field is nil.

### Rule 7: Count the work and report it

Keep a `Stats` struct in `State`.
Count the planned items before the first write.
Count the created items after the last write.
At the end of `RunX`, log the stats and print a summary.

## Domain package

### Rule 8: Carry all the data on State with lenses

- Mark `State`, `Options`, `Stats`, `Connections`, and `Resources` with `// fp-go:Lens`.
- Generate the lenses with the `go:generate` line in `types.go`.
- When subcommands of one command share fields, embed the shared struct, for example `phenotype.State`.
- The shared package owns the shared lifecycle code. In `phenoannotation`, `phenotype` owns `Options`, `Connections`, `Resources`, `Connect`, `EnsureStore`, `OpenResources`, and `CloseResources`.
- Reuse the shared code in a new subcommand. Do not copy it.
- When a spec scope stops the reuse, open a prefactor ticket that moves the code to the shared package first.
- Put the composed lenses in `optics.go`.
- Export only the lenses that the `cli` package uses.

### Rule 9: Stop when the context is canceled

Start each exported `IOEither` function with `IOE.ChainEitherK(liveState)`.

```go
var liveState = E.FromError(contextError)

func contextError(s State) error { return StateContext.Get(s).Err() }
```

### Rule 10: Close each resource and keep each close error

- When one function opens and closes a resource, use `IOE.Bracket` or `IOE.WithResource`.
- When two close steps fail, join the two errors with `errors.Join`.
- Return each close error. Do not discard it with `_ =`.

### Rule 11: Keep effects raw, and add context to errors

- Wrap a standard library function that returns a value and an error with `IOE.EitherizeN` in a package `var`. Bind the fixed arguments with `F.Bind23of3` or another bind function. The package `ioeither/file` has `Open` and `Create`, but it has no wrapper for `os.OpenFile`.
- Use `IOE.TryCatchError` only for a call that `IOE.EitherizeN` cannot wrap, for example a method call on a client.
- Put only the raw call in an `IOE.TryCatchError` callback.
- Read lens values into local variables before the `IOE.TryCatchError` call.
- Add context to an error with `IOE.MapLeft` and a named function, for example `F.Bind1st(createSpecError, desc)`.
- Log from a pipe with `IOE.ChainFirstConsumer` and a method on `State`, for example `logCreated`.

### Rule 12: Build each protobuf request in one function

Protobuf messages have no lenses.
Build each request in one named function with a struct literal.
Put this comment on the function:

```go
// fp-go:allow-struct-literal protobuf request message has no fp-go lenses
```

### Rule 13: Trust a checked invariant

An invariant is a fact that an earlier step makes true.
After that step, use the fact directly, for example `rows[0]`.
Do not check the fact again with `Option` or `Either`.
Put a short comment on that line.
The comment names the step that makes the fact true.

```go
curator := recordL.AssignedBy.Get(rows[0]) // groups are non-empty: built by groupByDescriptor
```

## Input files

### Rule 14: When the subcommand reads a CSV file, read it through filesql

- Open the input as an `io.ReadCloser` from a local file (`OpenCSV`) or from S3 (`openS3Reader`). One read path then serves the two sources.
- Load the stream into SQLite with `filesql.NewBuilder().AddReader(...).Open(ctx)` in `IOE.TryCatchError` (`OpenCSVDB`).
- Read the rows with `bun` into a struct with `bun` tags.
- Keep the file sequence with `ORDER BY rowid`.
- Close the stream and the database with `IOE.Bracket` or `IOE.WithResource`.

Rule 4 opens the input stream in `Before`.
The SQL query and the row checks stay in `RunX`.

### Rule 15: Check all the rows before the first write

- Put the row checks in the SQL query as `CASE ... END AS row_error`.
- Convert each row to an `Either` with a pure function, for example `classifyRow`.
- Separate the errors from the records with `A.PartitionMap`.
- Log each bad row, then return an error with the count of bad rows.
- Send no request to a service until all the rows pass.

## Verification

### Rule 16: Run the gates in each command package

Each `internal/<tool>/cli` package has a `gates_test.go` file.
The file runs all the `pipelinecheck` rules and `loomcheck`.

1. Copy `internal/phenoannotation/cli/gates_test.go` into the new package.
2. Set `roots` to the packages of the command.
3. Keep `cmd/<tool>` out of `roots`.

The `pipelinecheck` rules do not read `_test.go` files.
A reviewer must check test helpers for local closures and move each one to a package-level function.

Before you present a change, run these commands at the project root:

```sh
golangci-lint fmt
golangci-lint run ./...
go test ./...
```

Then run `gopls check -severity=hint` on each changed `.go` file.

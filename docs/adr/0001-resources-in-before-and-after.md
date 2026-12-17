# Open outside resources in Before and close them in After

Each subcommand opens its outside resources in the `urfave/cli/v3` `Before` hook and closes them in the `After` hook.
The resources are the logger, the object store, the gRPC connections, and the input streams.
`Before` puts them in one `Resources` struct on the context, and `RunX` reads that struct.
This shape keeps `RunX` free of setup work and gives each resource one place to close.

## Considered Options

- **We considered a global registry, as in `internal/cli/`.** The cobra `PreRunE` hooks put readers and clients in `internal/registry`. No hook closes the readers. We did not use this option because the registry is global state and hides the dependencies of a run.
- **We considered `IOE.Bracket` in `RunX`.** This option keeps each open step next to its close step. We did not use it because `RunX` then mixes setup with the domain steps.

## Consequences

- `Before` runs before the library checks the required flags. `Before` must skip the open step when a required flag is blank.
- When `Before` fails, `After` gets the old context. `Before` must close each resource that it opened before the failure.

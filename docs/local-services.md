# Local services

Use these recipes to run a command against the stock and annotation services on your own machine.
They serve every command that uses those two services, for example `phenoannotation` and `import stockcenter`.

## Start

```bash
just local-services::load                 # first time only
just local-services::up
eval "$(just local-services::check)"      # tests the setup and sets the host and port variables
just local-services::down
```

Run `just --usage local-services::<recipe>` to see the options of a recipe.

## What runs where

| Part | Where it runs | Port |
| --- | --- | --- |
| Stock service | Native program, built from Git | 9345 |
| Annotation service | Native program, built from Git | 9250 |
| NATS | Docker, started by `up` if missing | 4222 |
| ArangoDB 3.12 | Docker, which you start yourself | 8529 |

- `up` builds `origin/develop` of the `modware-stock` and `modware-annotation` clones that sit beside this repository.
  Pass `--stock-ref` or `--annotation-ref` to build another branch or commit. Uncommitted changes are not included.
- Logs, process IDs, and programs are in `local-services/` inside the main `.git` directory. All worktrees share them.
- Redis is not used. It is an optional cache of the stock service.

## Requirements

- `ARANGO_PASSWORD` holds the ArangoDB `root` password.
- `cluster-ops` is cloned at `CLUSTER_OPS_PATH`, or at `~/Projects/devenv/golang/cluster-ops`.
  It owns the dump and restore recipes that `load` calls.
- `load --fresh yes` also needs `.env.dev.dcr-experiments` in `cluster-ops`. The dump recipe gets its own kubeconfig.

## Reload the data

**Warning:** `--overwrite yes` erases all local changes in the `stock` and `annotation` databases.

```bash
just local-services::down
just local-services::load --overwrite yes               # newest saved dumps
just local-services::load --overwrite yes --fresh yes   # new dumps from the dev namespace
just local-services::up
```

- `load` stops if either database exists, unless you pass `--overwrite yes`. It never touches another database.
- `load` stops if the services run, because they prepare their collections and views only when they start.
- `phenoannotation create-strains` creates duplicate strains if you run it twice on the same data. Reload before you run it again.

## Why the services do not run in Docker

The service Dockerfiles build amd64 programs, which an Apple silicon Mac must emulate.
`go run` is not used either: when you stop it, the server stays alive and keeps its port.

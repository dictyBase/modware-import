# modware-import

[![License](https://img.shields.io/badge/License-BSD%202--Clause-blue.svg)](LICENSE)   
![Build](https://github.com/dictyBase/modware-import/workflows/Build/badge.svg)
![Last commit](https://badgen.net/github/last-commit/dictyBase/modware-import/develop)   
[![Funding](https://badgen.net/badge/Funding/Rex%20L%20Chisholm,dictyBase,DCR/yellow?list=|)](https://reporter.nih.gov/project-details/10024726)

CLI application suite for importing and managing dictyBase data, including feature annotations, gene data, and development tools.

## Table of Contents

- [Overview](#overview)
- [Components](#components)
  - [Feature Annotation CLI](#feature-annotation-cli)
  - [Import CLI](#import-cli)
  - [Kubernetes Deployment CLI](#kubernetes-deployment-cli)
  - [Phenotype Annotation CLI](#phenotype-annotation-cli)
    - [create-phenotypes](#create-phenotypes)
  - [Mock gRPC Server](#mock-grpc-server)
    - [Features](#features)
    - [Quick Start](#quick-start)
    - [Testing](#testing)
    - [Architecture](#architecture)
- [Project Status](#project-status)

## Overview

This repository contains a comprehensive suite of CLI tools for managing dictyBase data operations:

- **Feature Annotation CLI**: Modern gRPC-based tools for loading, updating, and managing feature annotations from various data sources
- **Import CLI**: Legacy data migration tools with S3 integration for importing dictyBase data during migration
- **Kubernetes Deployment CLI**: Tools for deploying and running import commands in Kubernetes clusters
- **Mock gRPC Server**: Development and testing tool that provides a complete implementation of the FeatureAnnotationService

## Components

### Feature Annotation CLI

A production CLI application for importing and managing dictyBase feature annotation data. The CLI provides six main commands for different data operations:

- **`load-feature-annotation`** - Load feature annotations from ArangoDB to gRPC service
- **`load-csv-to-arangodb`** - Update ArangoDB collection from CSV file with batch processing
- **`gene-updater`** - Update gene annotations by stripping HTML and using gRPC
- **`gene-product-updater`** - Update gene products from legacy database
- **`load-gene-product-from-csv`** - Load gene products from CSV files
- **`load-synonyms`** - Load synonyms from ArangoDB to gRPC service

For detailed usage instructions, command options, and examples, see the [Feature Annotation CLI Reference](docs/featureannotation.md).

### Import CLI

A legacy command-line application for importing dictyBase data during migration. Supports importing various types of data including:

- **ArangoDB Management** - Database schema and data management operations
- **Data File Processing** - Handling and transformation of data files  
- **Ontology Management** - Import and management of ontological data
- **Stock Center Data** - Loading of stock center information
- **UniProt ID Mapping** - Protein identifier mapping operations

The tool supports S3 integration for file storage and can process CSV formatted data from various sources.

For complete command reference and usage examples, see the [Importer Documentation](docs/import.md).

### Kubernetes Deployment CLI

A command-line tool for deploying and running import commands in Kubernetes clusters. Provides:

- **Cluster Deployment** - Deploy import operations as Kubernetes jobs
- **S3 Integration** - Configure S3 access for input files and log storage
- **Namespace Management** - Target specific Kubernetes namespaces
- **Log Management** - Centralized logging with S3 backup

For deployment guides and configuration details, see the [Kubernetes Deployment](docs/k8s.md).

### Phenotype Annotation CLI

The `phenoannotation` binary turns create workbooks into reviewable CSV files. The `normalize` subcommand uses no service credentials, no ontology download, and no cluster access. It does not change a stock or an annotation.

```sh
phenoannotation normalize --folder ./kosher-files
phenoannotation normalize --folder ./kosher-files --out ./batch-01 --sheet "Sheet 1"
```

The `--folder` flag is required. A blank value stops the command. The `--out` flag is optional. Its default is `pheno_normalize` in the current directory, and the directory must not exist. Without `--sheet`, the command reads the first worksheet of each workbook.

The command writes three files to the output directory:

- `phenotype.csv`: valid rows with a DBS strain ID.
- `new-strain.csv`: valid rows without a DBS strain ID. Each row requests one new strain.
- `rejects.csv`: errors and warnings with `source_file` and `source_row`.

Exit codes:

- `0`: all nonblank rows are valid. Warnings can occur.
- `2`: one or more rows are not valid. Examine `rejects.csv` before you use the batch.
- `1`: the command failed and wrote no output directory.

The `create-strains` and `create-phenotypes` subcommands read these files. Examine `rejects.csv` before the next step.

#### create-phenotypes

The `create-phenotypes` subcommand adds the phenotypes in `phenotype.csv` to the annotation service. The strain of each row must be in the stock service.

The command does these steps in sequence:

1. It examines all CSV rows with one SQL query. It logs each bad row and stops if one or more rows are bad.
2. It sends one stock service request for each different `strain_id`. It stops if a strain is not there. The error message shows all the strains that it did not find.
3. It sends one annotation service request for each row, in the CSV row sequence. It stops at the first error.
4. It logs a `create-phenotypes summary` event and writes `Phenotypes created: <created> / <total>` to stdout.

The command sends no request to the annotation service before it completes steps 1 and 2. The command does not look for phenotypes that the annotation service has. Thus, if you start the command again, it sends all the rows again.

The command has these flags:

| Flag | Default | Description |
| --- | --- | --- |
| `--input` | `pheno_normalize/phenotype.csv` | The CSV path in folder mode, or a bare file name in bucket mode. |
| `--input-source` | `folder` | The input source. The value is `folder` or `bucket`. |
| `--s3-bucket` | `dictybase` | The S3 bucket in bucket mode. |
| `--s3-bucket-path` | `import/data/phenoannotation` | The key prefix in bucket mode. |
| `--batch` | none | The batch folder name. This flag is necessary in bucket mode. |
| `--s3-server` | `minio` | The S3 server host (`MINIO_SERVICE_HOST`). |
| `--s3-server-port` | none | The S3 server port (`MINIO_SERVICE_PORT`). This flag is necessary in bucket mode. |
| `--access-key` | none | The S3 access key (`user`). This flag is necessary in bucket mode. |
| `--secret-key` | none | The S3 secret key (`pass`). This flag is necessary in bucket mode. |
| `--stock-grpc-host` | none | The stock service host (`STOCK_API_SERVICE_HOST`). This flag is necessary. |
| `--stock-grpc-port` | none | The stock service port (`STOCK_API_SERVICE_PORT`). This flag is necessary. |
| `--annotation-grpc-host` | none | The annotation service host (`ANNOTATION_API_SERVICE_HOST`). This flag is necessary. |
| `--annotation-grpc-port` | none | The annotation service port (`ANNOTATION_API_SERVICE_PORT`). This flag is necessary. |
| `--log-file` | none | A file that also gets the logs. The file mode is `0o600`. |
| `--log-level` | `info` | The log level. The value is `debug`, `info`, `warn`, or `error`. |
| `--log-format` | `json` | The log format. The value is `json` or `text`. |

The names in parentheses are the environment variables that supply a flag value. In folder mode, the log file must not be the input file.

In bucket mode, the command reads one S3 object:

- `dictybase/import/data/phenoannotation/<batch>/phenotype.csv`

Start the command in folder mode:

```sh
phenoannotation create-phenotypes \
  --input ./pheno_normalize/phenotype.csv \
  --stock-grpc-host 127.0.0.1 \
  --stock-grpc-port 9560 \
  --annotation-grpc-host 127.0.0.1 \
  --annotation-grpc-port 9570 \
  --log-file ./create-phenotypes.log
```

Start the job in bucket mode:

```sh
just phenoannotation::create-phenotypes \
  --tag <tag> \
  --k8s-config <path> \
  --batch 2026-12-rdodson
```

The Dagu workflow `dagu-phenoannotation-create-phenotypes.yaml` starts the same job. Its parameters are in `schemas/phenoannotation-create-phenotypes-params.json`.

### Mock gRPC Server

A development and testing tool that implements a complete `FeatureAnnotationService` for integration testing of gRPC clients.

#### Features

- **Complete gRPC Implementation**: All 8 FeatureAnnotationService methods (Create, Get, Update, Delete, AddTag, UpdateTag, RemoveTag, List operations)
- **Thread-Safe Storage**: In-memory storage with indexes for efficient lookups
- **Mock Data**: Pre-loaded with 5 realistic feature annotations (actA, myoB, pakA, rasG, discoidin1)
- **gRPC Reflection**: Enabled for easy testing with `grpcurl`
- **Configurable**: CLI options for port, logging, and TLS

#### Quick Start

```bash
# Build and run
cd cmd/mock-grpc-server
go build -o mock-grpc-server .
./mock-grpc-server --port 9000 --log-level info

# Test with grpcurl
grpcurl -plaintext localhost:9000 list
grpcurl -plaintext -d '{"id": "DDB_G0267398"}' \
  localhost:9000 dictybase.feature_annotation.FeatureAnnotationService/GetFeatureAnnotation
```

#### Testing

The server supports comprehensive testing scenarios:

- **Service Discovery**: `grpcurl -plaintext localhost:9000 list`
- **Data Retrieval**: Pre-loaded annotations for immediate testing
- **CRUD Operations**: Full create, read, update, delete functionality
- **Validation Testing**: Email formats, DOI patterns, required fields

#### Architecture

Thread-safe in-memory storage with indexed lookups, comprehensive validation, and graceful shutdown handling.


## Project Status

![Open Issues](https://badgen.net/github/open-issues/dictyBase/modware-import)
![Open PRS](https://badgen.net/github/open-prs/dictyBase/modware-import)


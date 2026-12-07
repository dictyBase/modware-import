# Justfile for phenoannotation

namespace      := "dictybase"
github_user    := "sba964"
platform       := "linux/amd64"
platform_multi := "linux/amd64,linux/arm64"
image          := namespace + "/phenoannotation"
ghcr_image     := "ghcr.io/" + image

set default-list := true

# ─────────────────────────────────────────────
# Local image builds (macOS dev)
# ─────────────────────────────────────────────

# Build the phenoannotation image for the target platform and load it into
# the local Docker image store.
# Usage: just phenoannotation::build [--tag <tag>]
[arg("tag", long="tag", short="t", help="Image tag (default latest)")]
[group('phenoannotation-images')]
[no-cd]
build tag="latest":
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{ invocation_directory() }}"
    docker buildx build \
        --platform {{ platform }} \
        -f "${root}/build/package/Dockerfile.phenoannotation" \
        -t "{{ ghcr_image }}:"{{ quote(tag) }} \
        --load \
        "${root}"

# Build and push the multi-arch phenoannotation image to GitHub Container
# Registry. No CI workflow publishes this image, so the Dagu job pulls it from
# ghcr in every environment.
# Usage: just phenoannotation::push-ghcr-multi [--tag <tag>]
[arg("tag", long="tag", short="t", help="Image tag (default latest)")]
[group('phenoannotation-images')]
[no-cd]
push-ghcr-multi tag="latest":
    #!/usr/bin/env bash
    set -euo pipefail

    root="{{ invocation_directory() }}"

    tag={{ quote(tag) }}
    if [ -z "${tag}" ]; then
        echo "ERROR: no tag. Pass --tag <tag>." >&2
        exit 1
    fi

    if [ -z "${GITHUB_REGISTRY_TOKEN:-}" ]; then
        echo "ERROR: GITHUB_REGISTRY_TOKEN is not set — required to log in to ghcr.io." >&2
        exit 1
    fi

    echo "${GITHUB_REGISTRY_TOKEN}" | docker login ghcr.io -u "{{ github_user }}" --password-stdin
    docker buildx build \
        --platform {{ platform_multi }} \
        -f "${root}/build/package/Dockerfile.phenoannotation" \
        -t "{{ ghcr_image }}:${tag}" \
        --push \
        "${root}"

# ─────────────────────────────────────────────
# Phenotype annotation jobs
# ─────────────────────────────────────────────

# Launch a create-strains job that reads <s3-bucket-path>/<batch>/<input> from MinIO,
# creates one stock strain per unique descriptor, and writes
# <s3-out-path>/<batch>/<out> with the new DBS IDs. Refuses to run when that
# output already exists. Prints only the Job name.
# MinIO credentials come from the minio secret keys user/pass. The stock-api
# and minio Service links in the job namespace supply the endpoints.
# The Job never retries: a rerun creates new, duplicate strains.
# Optional flags and defaults: --s3-bucket dictybase,
# --s3-bucket-path import/data/phenoannotation,
# --s3-out-path export/data/phenoannotation, --input new-strain.csv,
# --out created-strain.csv, --k8s-namespace dev.
# Usage: just phenoannotation::create-strains --tag <tag> --k8s-config <path> --batch <batch> [OPTIONS]
[arg("tag", long="tag", short="t", help="Image tag to run (required)")]
[arg("k8s_config", long="k8s-config", short="c", help="Path to the kubeconfig file (required)")]
[arg("batch", long="batch", help="Batch folder name, for example 2026-12-rdodson (required)")]
[arg("s3_bucket", long="s3-bucket", short="b", help="S3 bucket name (default dictybase)")]
[arg("s3_bucket_path", long="s3-bucket-path", short="p", help="Input key prefix inside the S3 bucket (default import/data/phenoannotation)")]
[arg("s3_out_path", long="s3-out-path", help="Output key prefix inside the S3 bucket (default export/data/phenoannotation)")]
[arg("input", long="input", short="i", help="Input CSV file name in the input batch path (default new-strain.csv)")]
[arg("out", long="out", short="o", help="Output CSV file name in the output batch path (default created-strain.csv)")]
[arg("k8s_namespace", long="k8s-namespace", short="n", help="Kubernetes namespace (default dev)")]
[group('phenoannotation-jobs')]
[no-cd]
create-strains tag="" k8s_config="" batch="" s3_bucket="dictybase" s3_bucket_path="import/data/phenoannotation" s3_out_path="export/data/phenoannotation" input="new-strain.csv" out="created-strain.csv" k8s_namespace="dev":
    #!/usr/bin/env bash
    set -euo pipefail

    tag={{ quote(tag) }}
    k8s_config={{ quote(k8s_config) }}
    batch={{ quote(batch) }}
    s3_bucket={{ quote(s3_bucket) }}
    s3_bucket_path={{ quote(s3_bucket_path) }}
    s3_out_path={{ quote(s3_out_path) }}
    input={{ quote(input) }}
    out={{ quote(out) }}
    k8s_namespace={{ quote(k8s_namespace) }}

    if [ -z "${tag}" ] || [ -z "${k8s_config}" ]; then
        echo "ERROR: tag and kubeconfig are required. Pass --tag <tag> --k8s-config <path>." >&2
        exit 1
    fi
    if [[ ! "${batch}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
        echo "ERROR: --batch is required and must be one folder name of letters, digits, '.', '_', or '-', got '${batch}'." >&2
        exit 1
    fi
    if [ -z "${s3_bucket}" ] || [ -z "${s3_out_path}" ] || [ -z "${k8s_namespace}" ]; then
        echo "ERROR: --s3-bucket, --s3-out-path, and --k8s-namespace must not be empty." >&2
        exit 1
    fi
    for name in "${input}" "${out}"; do
        case "${name}" in
            "" | . | .. | */*)
                echo "ERROR: --input and --out must be bare file names, got '${name}'." >&2
                echo "Set the key prefixes with --s3-bucket-path and --s3-out-path." >&2
                exit 1
                ;;
        esac
    done
    if [ "${input}" = "${out}" ]; then
        echo "ERROR: --out must differ from --input." >&2
        exit 1
    fi

    image_ref="{{ ghcr_image }}:${tag}"
    echo "Submitting create-strains job (${image_ref}, namespace ${k8s_namespace})" >&2

    # jq builds the manifest so that every parameter is a JSON string,
    # whatever characters it holds.
    jq -n \
        --arg namespace "${k8s_namespace}" \
        --arg image "${image_ref}" \
        --arg bucket "${s3_bucket}" \
        --arg prefix "${s3_bucket_path}" \
        --arg batch "${batch}" \
        --arg outprefix "${s3_out_path}" \
        --arg input "${input}" \
        --arg out "${out}" \
        '{
          apiVersion: "batch/v1",
          kind: "Job",
          metadata: {generateName: "phenoannotation-create-strains-", namespace: $namespace},
          spec: {
            backoffLimit: 0,
            ttlSecondsAfterFinished: 120,
            template: {
              spec: {
                restartPolicy: "Never",
                containers: [{
                  name: "phenoannotation-create-strains",
                  image: $image,
                  envFrom: [{secretRef: {name: "minio"}}],
                  args: [
                    "create-strains",
                    "--input-source", "bucket",
                    "--s3-bucket", $bucket,
                    "--s3-bucket-path", $prefix,
                    "--batch", $batch,
                    "--s3-out-path", $outprefix,
                    "--input", $input,
                    "--out", $out
                  ]
                }]
              }
            }
          }
        }' |
        kubectl create -f - --kubeconfig "${k8s_config}" -n "${k8s_namespace}" -o jsonpath='{.metadata.name}'

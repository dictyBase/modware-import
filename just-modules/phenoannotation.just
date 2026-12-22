# Justfile for phenoannotation

namespace      := "dictybase"
github_user    := "sba964"
platform       := "linux/amd64"
platform_multi := "linux/amd64,linux/arm64"
image          := namespace + "/phenoannotation"
ghcr_image     := "ghcr.io/" + image

set default-list := true

# ─────────────────────────────────────────────
# Local development
# ─────────────────────────────────────────────

# Build phenoannotation and install its zsh completion script.
# Usage: just phenoannotation::zsh-completion [--bin-dir <dir>] [--completion-dir <dir>]
[arg("bin_dir", long="bin-dir", help="Directory for the built binary (default $HOME/bin)")]
[arg("completion_dir", long="completion-dir", help="Directory on zsh fpath for _phenoannotation (default $HOME/.config/zsh/completions)")]
[group('phenoannotation-dev')]
[no-cd]
zsh-completion bin_dir="" completion_dir="":
    #!/usr/bin/env bash
    set -euo pipefail
    root="{{ invocation_directory() }}"
    bin_dir={{ quote(bin_dir) }}
    completion_dir={{ quote(completion_dir) }}
    bin_dir="${bin_dir:-${HOME}/bin}"
    completion_dir="${completion_dir:-${HOME}/.config/zsh/completions}"

    mkdir -p "${bin_dir}" "${completion_dir}"
    (cd "${root}" && go build -buildvcs=false -o "${bin_dir}/phenoannotation" ./cmd/phenoannotation)
    "${bin_dir}/phenoannotation" completion zsh > "${completion_dir}/_phenoannotation"

    if ! grep -qs "${completion_dir/#$HOME/\~}" "${HOME}/.zshrc" && ! grep -qs "${completion_dir}" "${HOME}/.zshrc"; then
        echo "Add fpath=(${completion_dir} \$fpath) before compinit in ~/.zshrc, then run: exec zsh" >&2
    fi
    echo "Installed ${bin_dir}/phenoannotation and ${completion_dir}/_phenoannotation"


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
# The pushed tag is <tag>-<short commit>, with -dirty for uncommitted changes.
# Usage: just phenoannotation::push-ghcr-multi [--tag <tag>]
[arg("tag", long="tag", short="t", help="Image tag prefix; the short commit is added (default latest)")]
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
    commit=$(git -C "${root}" describe --always --dirty --abbrev=7 --exclude '*')
    tag="${tag}-${commit}"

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
    echo "Pushed {{ ghcr_image }}:${tag}"

# ─────────────────────────────────────────────
# Phenotype annotation jobs
# ─────────────────────────────────────────────

# Create one strain per descriptor and add its phenotypes. The job logs each DBS ID.
# The stock-api, annotation-api, and minio Service links supply the endpoints.
# The job must not retry because a second run creates duplicate strains.
# Usage: just phenoannotation::create-strains --tag <tag> --k8s-config <path> --batch <batch> [OPTIONS]
[arg("tag", long="tag", short="t", help="Image tag to run (required)")]
[arg("k8s_config", long="k8s-config", short="c", help="Path to the kubeconfig file (required)")]
[arg("batch", long="batch", help="Batch folder name, for example 2026-12-rdodson (required)")]
[arg("s3_bucket", long="s3-bucket", short="b", help="S3 bucket name (default dictybase)")]
[arg("s3_bucket_path", long="s3-bucket-path", short="p", help="Input key prefix inside the S3 bucket (default import/data/phenoannotation)")]
[arg("input", long="input", short="i", help="Input CSV file name in the input batch path (default new-strain.csv)")]
[arg("k8s_namespace", long="k8s-namespace", short="n", help="Kubernetes namespace (default dev)")]
[arg("log_level", long="log-level", short="l", help="Job log level: debug, info, warn, or error (default debug)")]
[group('phenoannotation-jobs')]
[no-cd]
create-strains tag="" k8s_config="" batch="" s3_bucket="dictybase" s3_bucket_path="import/data/phenoannotation" input="new-strain.csv" k8s_namespace="dev" log_level="debug":
    #!/usr/bin/env bash
    set -euo pipefail

    tag={{ quote(tag) }}
    k8s_config={{ quote(k8s_config) }}
    batch={{ quote(batch) }}
    s3_bucket={{ quote(s3_bucket) }}
    s3_bucket_path={{ quote(s3_bucket_path) }}
    input={{ quote(input) }}
    k8s_namespace={{ quote(k8s_namespace) }}
    log_level={{ quote(log_level) }}

    if [ -z "${tag}" ] || [ -z "${k8s_config}" ]; then
        echo "ERROR: tag and kubeconfig are required. Pass --tag <tag> --k8s-config <path>." >&2
        exit 1
    fi
    if [[ ! "${batch}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
        echo "ERROR: --batch is required and must be one folder name of letters, digits, '.', '_', or '-', got '${batch}'." >&2
        exit 1
    fi
    if [ -z "${s3_bucket}" ] || [ -z "${k8s_namespace}" ]; then
        echo "ERROR: --s3-bucket and --k8s-namespace must not be empty." >&2
        exit 1
    fi
    case "${log_level}" in
        debug | info | warn | error) ;;
        *)
            echo "ERROR: --log-level must be debug, info, warn, or error, got '${log_level}'." >&2
            exit 1
            ;;
    esac
    case "${input}" in
        "" | . | .. | */*)
            echo "ERROR: --input must be a bare file name, got '${input}'." >&2
            echo "Set the key prefix with --s3-bucket-path." >&2
            exit 1
            ;;
    esac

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
        --arg input "${input}" \
        --arg level "${log_level}" \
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
                    "--input", $input,
                    "--log-level", $level
                  ]
                }]
              }
            }
          }
        }' |
        kubectl create -f - --kubeconfig "${k8s_config}" -n "${k8s_namespace}" -o jsonpath='{.metadata.name}'

# Add the phenotypes of existing strains from <s3-bucket-path>/<batch>/<input>
# to the annotation service. The job logs each created phenotype and a summary.
# Prints only the Job name.
# MinIO credentials come from the minio secret keys user/pass. The stock-api,
# annotation-api, and minio Service links in the job namespace supply the endpoints.
# The job must not retry because the command does not skip existing phenotypes.
# Usage: just phenoannotation::create-phenotypes --tag <tag> --k8s-config <path> --batch <batch> [OPTIONS]
[arg("tag", long="tag", short="t", help="Image tag to run (required)")]
[arg("k8s_config", long="k8s-config", short="c", help="Path to the kubeconfig file (required)")]
[arg("batch", long="batch", help="Batch folder name, for example 2026-12-rdodson (required)")]
[arg("s3_bucket", long="s3-bucket", short="b", help="S3 bucket name (default dictybase)")]
[arg("s3_bucket_path", long="s3-bucket-path", short="p", help="Input key prefix inside the S3 bucket (default import/data/phenoannotation)")]
[arg("input", long="input", short="i", help="Phenotype CSV file name in the input batch path (default phenotype.csv)")]
[arg("k8s_namespace", long="k8s-namespace", short="n", help="Kubernetes namespace (default dev)")]
[arg("log_level", long="log-level", short="l", help="Job log level: debug, info, warn, or error (default debug)")]
[group('phenoannotation-jobs')]
[no-cd]
create-phenotypes tag="" k8s_config="" batch="" s3_bucket="dictybase" s3_bucket_path="import/data/phenoannotation" input="phenotype.csv" k8s_namespace="dev" log_level="debug":
    #!/usr/bin/env bash
    set -euo pipefail

    tag={{ quote(tag) }}
    k8s_config={{ quote(k8s_config) }}
    batch={{ quote(batch) }}
    s3_bucket={{ quote(s3_bucket) }}
    s3_bucket_path={{ quote(s3_bucket_path) }}
    input={{ quote(input) }}
    k8s_namespace={{ quote(k8s_namespace) }}
    log_level={{ quote(log_level) }}

    if [ -z "${tag}" ] || [ -z "${k8s_config}" ]; then
        echo "ERROR: tag and kubeconfig are required. Pass --tag <tag> --k8s-config <path>." >&2
        exit 1
    fi
    if [[ ! "${batch}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
        echo "ERROR: --batch is required and must be one folder name of letters, digits, '.', '_', or '-', got '${batch}'." >&2
        exit 1
    fi
    if [ -z "${s3_bucket}" ] || [ -z "${s3_bucket_path}" ] || [ -z "${k8s_namespace}" ]; then
        echo "ERROR: --s3-bucket, --s3-bucket-path, and --k8s-namespace must not be empty." >&2
        exit 1
    fi
    case "${log_level}" in
        debug | info | warn | error) ;;
        *)
            echo "ERROR: --log-level must be debug, info, warn, or error, got '${log_level}'." >&2
            exit 1
            ;;
    esac
    case "${input}" in
        "" | . | .. | */*)
            echo "ERROR: --input must be a bare file name, got '${input}'." >&2
            echo "Set the key prefix with --s3-bucket-path." >&2
            exit 1
            ;;
    esac

    image_ref="{{ ghcr_image }}:${tag}"
    echo "Submitting create-phenotypes job (${image_ref}, namespace ${k8s_namespace})" >&2

    # jq builds the manifest so that every parameter is a JSON string,
    # whatever characters it holds.
    jq -n \
        --arg namespace "${k8s_namespace}" \
        --arg image "${image_ref}" \
        --arg bucket "${s3_bucket}" \
        --arg prefix "${s3_bucket_path}" \
        --arg batch "${batch}" \
        --arg input "${input}" \
        --arg level "${log_level}" \
        '{
          apiVersion: "batch/v1",
          kind: "Job",
          metadata: {generateName: "phenoannotation-create-phenotypes-", namespace: $namespace},
          spec: {
            backoffLimit: 0,
            ttlSecondsAfterFinished: 120,
            template: {
              spec: {
                restartPolicy: "Never",
                containers: [{
                  name: "phenoannotation-create-phenotypes",
                  image: $image,
                  envFrom: [{secretRef: {name: "minio"}}],
                  args: [
                    "create-phenotypes",
                    "--input-source", "bucket",
                    "--s3-bucket", $bucket,
                    "--s3-bucket-path", $prefix,
                    "--batch", $batch,
                    "--input", $input,
                    "--log-level", $level
                  ]
                }]
              }
            }
          }
        }' |
        kubectl create -f - --kubeconfig "${k8s_config}" -n "${k8s_namespace}" -o jsonpath='{.metadata.name}'

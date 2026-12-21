# Justfile for the local stock and annotation services.
# Read docs/local-services.md for the reasons behind these rules.

set default-list := true

# Bash shared by every recipe.
# State lives in the Git common directory, so all worktrees share one record
# of the running services and Git never tracks it.
common := '''
die() { echo "ERROR: $*" >&2; exit 1; }

ARANGO_URL="http://localhost:8529"
STOCK_PORT=9345
ANNOTATION_PORT=9250
NATS_PORT=4222
NATS_CONTAINER="nats-local"
GIT_COMMON=$(git -C "${ROOT}" rev-parse --path-format=absolute --git-common-dir)
STATE_DIR="${GIT_COMMON}/local-services"
SOURCE_DIR=$(dirname "$(dirname "${GIT_COMMON}")")

need() {
    local c
    for c in "$@"; do
        command -v "${c}" >/dev/null || die "'${c}' is not installed."
    done
}

listening() { lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1; }

# The password goes through a curl config file, never through argv.
arango() {
    curl -sS --fail-with-body \
        -K <(printf 'user = "root:%s"\n' "${ARANGO_PASSWORD}") "${ARANGO_URL}$1" "${@:2}"
}

# query <database> <aql>: prints the first result as raw text.
query() {
    jq -n --arg q "$2" '{query: $q}' |
        arango "/_db/$1/_api/cursor" -d @- | jq -r '.result[0] // empty'
}

databases() { arango /_api/database | jq -r '.result[]'; }

require_arango() {
    [ -n "${ARANGO_PASSWORD:-}" ] || die "ARANGO_PASSWORD is not set."
    arango /_api/version >/dev/null ||
        die "cannot log in to ArangoDB at ${ARANGO_URL} as root. Start the ArangoDB 3.12 container first."
}

# running <name>: true if the recorded process is still the one that up started.
running() {
    local pid
    pid=$(cat "${STATE_DIR}/$1.pid" 2>/dev/null) || return 1
    [[ "$(ps -o command= -p "${pid}" 2>/dev/null)" == "${STATE_DIR}/bin/modware-$1 "* ]]
}
'''

# Build the stock and annotation services from Git and run them in the background.
# Starts NATS in Docker if nothing listens on its port. Run load first.
# Usage: just local-services::up [--stock-ref <ref>] [--annotation-ref <ref>]
[arg("stock_ref", long="stock-ref", help="modware-stock branch or commit (default origin/develop)")]
[arg("annotation_ref", long="annotation-ref", help="modware-annotation branch or commit (default origin/develop)")]
[group('local-services')]
[no-cd]
up stock_ref="origin/develop" annotation_ref="origin/develop":
    #!/usr/bin/env bash
    set -euo pipefail
    ROOT={{ quote(justfile_directory()) }}
    {{ common }}
    need curl docker git go jq lsof
    stock_ref={{ quote(stock_ref) }}
    annotation_ref={{ quote(annotation_ref) }}

    for port in "${STOCK_PORT}" "${ANNOTATION_PORT}"; do
        if listening "${port}"; then
            die "port ${port} is in use. Run 'just local-services::down', or stop the program that uses it."
        fi
    done
    require_arango
    existing=$(databases)
    for db in stock annotation; do
        grep -qxF "${db}" <<< "${existing}" ||
            die "database '${db}' does not exist. Run 'just local-services::load' first."
    done

    mkdir -p "${STATE_DIR}/bin"
    build_dir=$(mktemp -d)
    trap 'rm -rf "${build_dir}"' EXIT

    # Export the commit instead of checking it out, so the clone is untouched.
    build() {
        local name="$1" ref="$2" repo="${SOURCE_DIR}/modware-$1" sha
        [ -d "${repo}" ] || die "no clone of modware-${name} at ${repo}."
        git -C "${repo}" fetch --quiet origin || die "cannot fetch modware-${name}."
        sha=$(git -C "${repo}" rev-parse --verify --quiet "${ref}^{commit}") ||
            die "modware-${name} has no branch or commit '${ref}'."
        echo "Building modware-${name} ${ref} (${sha:0:7})" >&2
        mkdir "${build_dir}/${name}"
        git -C "${repo}" archive "${sha}" | tar -x -C "${build_dir}/${name}"
        (cd "${build_dir}/${name}" &&
            go build -buildvcs=false -o "${STATE_DIR}/bin/modware-${name}" "./cmd/modware-${name}")
    }
    build stock "${stock_ref}"
    build annotation "${annotation_ref}"

    if ! listening "${NATS_PORT}"; then
        echo "Starting NATS" >&2
        docker start "${NATS_CONTAINER}" >/dev/null 2>&1 ||
            docker run -d --name "${NATS_CONTAINER}" \
                -p "127.0.0.1:${NATS_PORT}:4222" nats:2-alpine >/dev/null
        touch "${STATE_DIR}/nats"
    fi

    # Start the built program, not 'go run': stopping 'go run' leaves the
    # server alive and its port in use.
    start() {
        local name="$1" port="$2" log="${STATE_DIR}/$1.log"
        ARANGODB_USER=root ARANGODB_PASS="${ARANGO_PASSWORD}" \
        ARANGODB_SERVICE_HOST=localhost ARANGODB_SERVICE_PORT=8529 \
        NATS_SERVICE_HOST=localhost NATS_SERVICE_PORT="${NATS_PORT}" \
            nohup "${STATE_DIR}/bin/modware-${name}" --log-level info \
            start-server --port "${port}" </dev/null >"${log}" 2>&1 &
        local pid=$!
        echo "${pid}" >"${STATE_DIR}/${name}.pid"
        for _ in $(seq 30); do
            # Not running(): the new process shows another name until nohup
            # replaces itself with the service.
            kill -0 "${pid}" 2>/dev/null || break
            if listening "${port}"; then
                echo "modware-${name} listens on port ${port}. Log: ${log}" >&2
                return
            fi
            sleep 1
        done
        tail -n 20 "${log}" >&2
        die "modware-${name} did not start. Run 'just local-services::down' before you try again."
    }
    start stock "${STOCK_PORT}"
    start annotation "${ANNOTATION_PORT}"
    echo "Next: just local-services::check" >&2

# Reload the local stock and annotation databases from dumps of the dev namespace.
# Uses the newest saved dumps unless --fresh is yes. Stops if a database exists
# unless --overwrite is yes. Never touches another database.
# Usage: just local-services::load [--fresh yes|no] [--overwrite yes|no]
[arg("fresh", long="fresh", help="yes makes new dumps from the dev namespace first (default no)")]
[arg("overwrite", long="overwrite", help="yes erases the local stock and annotation data (default no)")]
[group('local-services')]
[no-cd]
load fresh="no" overwrite="no":
    #!/usr/bin/env bash
    set -euo pipefail
    ROOT={{ quote(justfile_directory()) }}
    {{ common }}
    need curl docker git jq lsof
    fresh={{ quote(fresh) }}
    overwrite={{ quote(overwrite) }}
    [[ "${fresh}" =~ ^(yes|no)$ ]] || die "--fresh must be yes or no, got '${fresh}'."
    [[ "${overwrite}" =~ ^(yes|no)$ ]] || die "--overwrite must be yes or no, got '${overwrite}'."

    # The services prepare their collections and views when they start, so a
    # reload under a running service leaves it with stale ones.
    for port in "${STOCK_PORT}" "${ANNOTATION_PORT}"; do
        if listening "${port}"; then
            die "port ${port} is in use. Run 'just local-services::down' before you load."
        fi
    done
    require_arango
    existing=$(databases)
    if [ "${overwrite}" = no ]; then
        for db in stock annotation; do
            if grep -qxF "${db}" <<< "${existing}"; then
                die "database '${db}' exists. Pass --overwrite yes to erase its local data."
            fi
        done
    fi

    ops="${CLUSTER_OPS_PATH:-${HOME}/Projects/devenv/golang/cluster-ops}"
    [ -d "${ops}" ] || die "no cluster-ops clone at ${ops}. Set CLUSTER_OPS_PATH."
    cd "${ops}"

    if [ "${fresh}" = yes ]; then
        env_file=".env.dev.dcr-experiments"
        [ -f "${env_file}" ] || die "no ${ops}/${env_file}. A fresh dump needs its cluster settings."
        # The subshell keeps the cluster settings away from the restore.
        (
            set -a
            source "./${env_file}"
            set +a
            for db in stock annotation; do
                just arangodb dump-remote-db --db-name "${db}" --namespace dev --output-dir scratch
            done
        )
    fi

    # Dump names end in a timestamp, so the last name is the newest.
    newest() {
        local files=()
        shopt -s nullglob
        files=(scratch/"$1"-[0-9]*.tar.gz)
        [ "${#files[@]}" -gt 0 ] || die "no saved dump of '$1' in ${ops}/scratch. Pass --fresh yes."
        echo "${files[${#files[@]}-1]}"
    }
    # Find both dumps before the first restore.
    stock_dump=$(newest stock)
    annotation_dump=$(newest annotation)

    restore() {
        just arangodb restore-docker-arangodb --input "$2" --database "$1" \
            --host localhost --port 8529 --user root --overwrite "${overwrite}"
    }
    restore stock "${stock_dump}"
    restore annotation "${annotation_dump}"
    echo "Loaded ${stock_dump} and ${annotation_dump}" >&2
    echo "Next: just local-services::up" >&2

# Test that the databases hold records and each service answers a read request.
# Prints only the export lines on stdout, so eval can use them.
# Usage: eval "$(just local-services::check)"
[group('local-services')]
[no-cd]
check:
    #!/usr/bin/env bash
    set -euo pipefail
    ROOT={{ quote(justfile_directory()) }}
    {{ common }}
    need curl git go jq
    require_arango

    # call <port> <method> <id>: the reply must hold the requested ID.
    call() {
        jq -n --arg id "$3" '{id: $id}' |
            go run github.com/fullstorydev/grpcurl/cmd/grpcurl@v1.9.3 \
                -plaintext -max-time 10 -d @ "localhost:$1" "$2" |
            jq -e --arg id "$3" '.data.id == $id' >/dev/null
    }
    # verify <database> <port> <method> <aql for one ID>
    verify() {
        local count id
        count=$(query "$1" "RETURN LENGTH($1)") || die "cannot read database '$1'. Run 'just local-services::load'."
        [ "${count:-0}" -gt 0 ] || die "database '$1' holds no records. Run 'just local-services::load'."
        echo "pass: database $1 holds ${count} records" >&2
        id=$(query "$1" "$4")
        [ -n "${id}" ] || die "database '$1' has no record to test with."
        call "$2" "$3" "${id}" || die "the $1 service on port $2 did not return ${id}. Run 'just local-services::up'."
        echo "pass: $1 service on port $2 returned ${id}" >&2
    }
    verify stock "${STOCK_PORT}" dictybase.stock.StockService/GetStrain \
        'FOR s IN stock FILTER STARTS_WITH(s.stock_id, "DBS") LIMIT 1 RETURN s.stock_id'
    verify annotation "${ANNOTATION_PORT}" dictybase.annotation.TaggedAnnotationService/GetAnnotation \
        'FOR a IN annotation FILTER a.is_obsolete == false LIMIT 1 RETURN a._key'

    echo "export STOCK_API_SERVICE_HOST=localhost STOCK_API_SERVICE_PORT=${STOCK_PORT}"
    echo "export ANNOTATION_API_SERVICE_HOST=localhost ANNOTATION_API_SERVICE_PORT=${ANNOTATION_PORT}"

# Stop only the services, and the NATS container, that up started.
# Usage: just local-services::down
[group('local-services')]
[no-cd]
down:
    #!/usr/bin/env bash
    set -euo pipefail
    ROOT={{ quote(justfile_directory()) }}
    {{ common }}
    need git lsof

    for name in stock annotation; do
        if running "${name}"; then
            kill "$(cat "${STATE_DIR}/${name}.pid")"
            for _ in $(seq 10); do
                running "${name}" || break
                sleep 1
            done
            if running "${name}"; then die "modware-${name} did not stop."; fi
            echo "Stopped modware-${name}" >&2
        fi
        rm -f "${STATE_DIR}/${name}.pid"
    done
    if [ -f "${STATE_DIR}/nats" ]; then
        docker stop "${NATS_CONTAINER}" >/dev/null
        rm -f "${STATE_DIR}/nats"
        echo "Stopped NATS" >&2
    fi

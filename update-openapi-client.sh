#!/usr/bin/env bash
# Regenerates the Go client in internal/ from the cyborgdb-service contract.
# Run from the project root:
#
#   ./update-openapi-client.sh
#
# CI runs this and fails if it changes anything, so the committed client
# always matches the newest cyborgdb-service on the package index.
#
# Where the spec comes from, first match wins:
#   CYBORGDB_SPEC=path/to/openapi.json   a spec file, to try an unreleased contract
#   CYBORGDB_SERVICE_BIN=path            an installed cyborgdb-service binary
#   (neither)                            the newest cyborgdb-service, pre-releases
#                                        included, pip-installed into a throwaway
#                                        venv; pip must reach the CodeArtifact
#                                        index (PIP_INDEX_URL), whose dev builds
#                                        follow the service's main branch
# A service binary is started on a free port with its own empty data directory,
# and the spec is read from GET /v1/openapi.json.
#
# Before generating, the spec is pre-processed:
#   - every `examples` key is removed: OpenAPI Generator 7.22.0 attaches the
#     wrong description to a property whose schema carries one. Keys of name
#     maps (`properties`, `paths`, ...) are names, and literal values
#     (`default`, `enum`, ...) are data, so an `examples` there is kept;
#   - everything marked `deprecated: true` is removed: operations, parameters
#     and schema properties (and their `required` entries). The deprecated
#     names exist for clients built before v0.19; this client uses only the
#     current ones, and its own deprecated names are hand-written aliases.
# cyborgdb-py and cyborgdb-js pre-process the same way; keep the rules in step.
#
# Needs: Go, Node.js (npx), Java 11+ for the generator, perl, and python3 to
# install the service.

set -euo pipefail

cd "$(dirname "$0")"

GENERATOR_CLI="@openapitools/openapi-generator-cli@2.44.1"  # the generator itself is pinned in openapitools.json

SOURCE=""
WORK="$(mktemp -d)"
SERVICE_PID=""
cleanup() {
    if [ -n "$SERVICE_PID" ]; then
        kill "$SERVICE_PID" 2>/dev/null || true
        wait "$SERVICE_PID" 2>/dev/null || true
    fi
    rm -rf "$WORK"
}
trap cleanup EXIT

# Starts the service binary $1 and saves the spec it serves to $WORK/served.json.
fetch_spec() {
    local bin="$1" port data log url
    port="$(node -e 'const s = require("net").createServer(); s.listen(0, "127.0.0.1", () => { console.log(s.address().port); s.close(); });')"
    data="$WORK/service"
    log="$WORK/service.log"
    mkdir -p "$data/disk" "$data/tmp"
    url="http://127.0.0.1:$port"
    # The service starts from $data, so a relative path must be made absolute
    # first; a bare command still resolves through PATH.
    case "$bin" in
        /*) ;;
        */*) bin="$PWD/$bin" ;;
    esac

    # A clean environment, so no CYBORGDB_* setting or config file from the
    # caller's shell (a KMS registry, a root key) can change what starts.
    (cd "$data" && exec env -i PATH="$PATH" HOME="$data" TMPDIR="$data/tmp" \
        PORT="$port" CYBORGDB_DB_TYPE=disk CYBORGDB_DISK_PATH="$data/disk" \
        "$bin") > "$log" 2>&1 &
    SERVICE_PID=$!

    local health=""
    for _ in $(seq 1 60); do
        if ! kill -0 "$SERVICE_PID" 2>/dev/null; then
            break
        fi
        # Bounded, so a service that accepts but never answers can't stall
        # the loop.
        if health="$(curl -fsS --max-time 2 "$url/v1/health" 2>/dev/null)"; then
            break
        fi
        sleep 1
    done
    if [ -z "$health" ]; then
        echo "Error: cyborgdb-service did not come up on port $port. Its log:" >&2
        cat "$log" >&2
        exit 1
    fi

    SOURCE="cyborgdb-service $(node -e 'console.log(JSON.parse(process.argv[1]).version ?? "?")' "$health")"

    curl -fsS --max-time 30 "$url/v1/openapi.json" -o "$WORK/served.json"
    kill "$SERVICE_PID" 2>/dev/null || true
    wait "$SERVICE_PID" 2>/dev/null || true
    SERVICE_PID=""
}

if [ -n "${CYBORGDB_SPEC:-}" ]; then
    echo "Spec: $CYBORGDB_SPEC (CYBORGDB_SPEC)"
    SOURCE="$CYBORGDB_SPEC"
    cp "$CYBORGDB_SPEC" "$WORK/served.json"
    SPEC_BASE="$(cd "$(dirname "$CYBORGDB_SPEC")" && pwd)"
elif [ -n "${CYBORGDB_SERVICE_BIN:-}" ]; then
    echo "Spec: served by $CYBORGDB_SERVICE_BIN"
    fetch_spec "$CYBORGDB_SERVICE_BIN"
    SPEC_BASE="$WORK"
else
    echo "Spec: served by the newest cyborgdb-service"
    python3 -m venv "$WORK/venv"
    # Public PyPI has only releases, so without the CodeArtifact index this
    # would quietly generate from the last release's contract. An index from
    # pip's own config (pip.conf) counts as well as PIP_INDEX_URL.
    pip_config="$("$WORK/venv/bin/pip" config list 2>/dev/null || true)"
    if [ -z "${PIP_INDEX_URL:-}${PIP_EXTRA_INDEX_URL:-}" ] && [[ "$pip_config" != *index-url* ]]; then
        echo "Error: no package index is configured, so pip would install the last" >&2
        echo "cyborgdb-service release from public PyPI rather than a build of service" >&2
        echo "main. Set PIP_INDEX_URL to the CodeArtifact cyborg-dev index, or set" >&2
        echo "CYBORGDB_SPEC or CYBORGDB_SERVICE_BIN." >&2
        exit 1
    fi
    "$WORK/venv/bin/pip" install --quiet --disable-pip-version-check --pre cyborgdb-service
    fetch_spec "$WORK/venv/bin/cyborgdb-service"
    SPEC_BASE="$WORK"
fi

# The pre-processed copy lives in $WORK, so relative external $refs (possible
# only in a CYBORGDB_SPEC file) are made absolute against the spec's directory.
node - "$WORK/served.json" "$WORK/openapi.json" "$SPEC_BASE" <<'JS'
const fs = require("node:fs");
const path = require("node:path");

const [src, dst, base] = process.argv.slice(2);
const HTTP_METHODS = new Set(["get", "put", "post", "delete", "patch", "head", "options", "trace"]);
const NAME_MAPS = new Set(["properties", "patternProperties", "$defs", "definitions", "components",
    "schemas", "paths", "responses", "parameters", "requestBodies", "headers", "securitySchemes",
    "links", "callbacks", "content", "encoding", "webhooks", "dependentSchemas"]);
const LITERALS = new Set(["example", "examples", "default", "enum", "const", "x-examples"]);

const deprecated = (node) => node !== null && typeof node === "object" && node.deprecated === true;
const isExternalRelative = (ref) =>
    !ref.startsWith("#") && !/^[a-z][a-z0-9+.-]*:/i.test(ref) && !path.isAbsolute(ref);

// Drops examples and everything deprecated, recursively. `mapKey` is set when
// `node` is a name map, to the key that holds it.
const prune = (node, mapKey = null) => {
    if (Array.isArray(node)) return node.filter((item) => !deprecated(item)).map((item) => prune(item));
    if (node === null || typeof node !== "object") return node;
    const out = {};
    for (const [key, value] of Object.entries(node)) {
        if (mapKey !== null) {
            if (!(mapKey === "properties" && deprecated(value))) out[key] = prune(value);
            continue;
        }
        if (key === "examples") continue;
        if (key === "$ref" && typeof value === "string" && isExternalRelative(value)) {
            out[key] = path.resolve(base, value);
            continue;
        }
        out[key] = LITERALS.has(key) ? value : prune(value, NAME_MAPS.has(key) ? key : null);
    }
    // Drop only the requirements of properties removed here; a required name
    // with no direct property (one inherited through allOf, say) stays.
    if (Array.isArray(out.required) && mapKey === null && node.properties && typeof node.properties === "object") {
        const removed = new Set(Object.keys(node.properties).filter((name) => deprecated(node.properties[name])));
        out.required = out.required.filter((name) => !removed.has(name));
    }
    return out;
};

const spec = JSON.parse(fs.readFileSync(src, "utf8"));
// A local Path Item reference ("#/components/pathItems/..."), resolved so its
// operations are filtered like inline ones. Other references stay as they are.
const resolveLocal = (ref) =>
    ref.slice(2).split("/")
        .map((part) => part.replace(/~1/g, "/").replace(/~0/g, "~"))
        .reduce((node, key) => (node !== null && typeof node === "object" ? node[key] : undefined), spec);
const paths = {};
for (const [route, raw] of Object.entries(spec.paths ?? {})) {
    let item = raw;
    if (typeof raw.$ref === "string" && raw.$ref.startsWith("#/")) {
        const target = resolveLocal(raw.$ref);
        if (target !== null && typeof target === "object") {
            const { $ref, ...siblings } = raw;
            item = { ...target, ...siblings };
        }
    }
    const kept = Object.fromEntries(
        Object.entries(item).filter(([key, op]) => !(HTTP_METHODS.has(key) && deprecated(op))),
    );
    // Drop a route only when it had operations and all were deprecated; a Path
    // Item with no inline operations (only a $ref, say) stays.
    const hadOps = Object.keys(item).some((key) => HTTP_METHODS.has(key));
    if (!hadOps || Object.keys(kept).some((key) => HTTP_METHODS.has(key))) paths[route] = kept;
}
spec.paths = paths;
fs.writeFileSync(dst, `${JSON.stringify(prune(spec), null, 2)}\n`);
JS

# The generator never deletes a file it no longer produces, so start empty;
# a removed schema must not leave its model behind. client_wrapper.go and
# .openapi-generator-ignore are hand-written and stay.
find internal -mindepth 1 -maxdepth 1 \
    ! -name client_wrapper.go ! -name .openapi-generator-ignore \
    -exec rm -rf {} +

echo "Generating the Go client..."
npx --yes "$GENERATOR_CLI" generate \
    -i "$WORK/openapi.json" \
    -g go \
    -o ./internal \
    --package-name internal \
    --additional-properties=isGoSubmodule=true,withGoMod=false

# Only the Go sources are kept: the generator's docs, tests, README and build
# scaffolding describe a standalone module this package is not.
find internal -mindepth 1 -maxdepth 1 \
    ! -name '*.go' ! -name .openapi-generator-ignore \
    -exec rm -rf {} +

# The contract carries documents as plain (nullable) strings, so no model
# should use format:binary. Fail rather than ship *os.File in a model.
if grep -l 'os\.File' internal/model_*.go; then
    echo "Error: a generated model uses *os.File (format:binary in the spec); documents must be UTF-8 strings" >&2
    exit 1
fi

# The service may return fields the spec doesn't list (and, with the
# deprecated properties stripped, it does: index_name, training_indexes), so
# the models must not reject unknown fields.
perl -pi -e 's/decoder\.DisallowUnknownFields\(\)//g' internal/model_*.go
if grep -l 'DisallowUnknownFields' internal/model_*.go; then
    echo "Error: strict field checking left in the models above" >&2
    exit 1
fi

# Debug logging dumps the full request/response, leaking the X-API-Key header,
# request bodies (encryption keys) and response bodies (minted user keys). Log
# only method/path/status instead (CodeQL go/clear-text-logging).
perl -pi -e '
    s|dump, err := httputil\.DumpRequestOut\(request, true\)|dump, err := []byte(fmt.Sprintf("%s %s", request.Method, request.URL.Path)), error(nil)|;
    s|dump, err := httputil\.DumpResponse\(resp, true\)|dump, err := []byte(resp.Status), error(nil)|;
    $_ = "" if m|"net/http/httputil"|;
' internal/client.go
if grep -q 'httputil' internal/client.go; then
    echo "Error: internal/client.go still dumps full requests/responses in debug logging" >&2
    exit 1
fi

gofmt -w internal

echo "Building..."
go build ./...
go vet ./internal

echo "OpenAPI client updated from $SOURCE."

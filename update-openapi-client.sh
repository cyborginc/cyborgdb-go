#!/bin/bash

set -e

# The spec's source of truth is cyborgdb-service. By default it's read from a
# sibling checkout; set CYBORGDB_SERVICE_DIR to point elsewhere, or pass the
# spec's path directly.
SERVICE_DIR="${CYBORGDB_SERVICE_DIR:-../cyborgdb-service}"
SPEC="${1:-$SERVICE_DIR/openapi/openapi.json}"

echo "Generating Go client from $SPEC..."

if [ ! -f "$SPEC" ]; then
    echo "Error: $SPEC not found!"
    echo "Usage: $0 [path/to/openapi.json]"
    echo "  or:  CYBORGDB_SERVICE_DIR=path/to/cyborgdb-service $0"
    exit 1
fi

# Check if openapi-generator-cli is installed
if ! command -v openapi-generator-cli &> /dev/null; then
    echo "Installing openapi-generator-cli..."
    npm install -g @openapitools/openapi-generator-cli
fi

# OpenAPI Generator 7.22.0 attaches the wrong description to a property whose
# schema carries `examples` (embedding_model got the X-Index-Key header's
# text). Examples don't affect the generated code, so drop them. Keep in
# step with the same block in the other SDKs' regen scripts.
SPEC_TMP_DIR=$(mktemp -d)
trap 'rm -rf "$SPEC_TMP_DIR"' EXIT
node -e '
const fs = require("fs");
const strip = (v) => {
    if (Array.isArray(v)) return v.map(strip);
    if (v && typeof v === "object") {
        const out = {};
        for (const [k, x] of Object.entries(v)) if (k !== "examples") out[k] = strip(x);
        return out;
    }
    return v;
};
fs.writeFileSync(process.argv[2], JSON.stringify(strip(JSON.parse(fs.readFileSync(process.argv[1], "utf8"))), null, 2));
' "$SPEC" "$SPEC_TMP_DIR/openapi.json"
SPEC="$SPEC_TMP_DIR/openapi.json"

# Backup custom wrapper file
echo "Backing up custom files..."
cp internal/client_wrapper.go /tmp/client_wrapper.go.bak

# Clean existing generated files
echo "Cleaning old generated files..."
rm -f internal/*.go

# Generate the Go client
echo "Generating Go client..."
openapi-generator-cli generate \
    -i "$SPEC" \
    -g go \
    -o ./internal \
    --package-name internal \
    --additional-properties=isGoSubmodule=true,withGoMod=false \
    --skip-validate-spec

# Restore custom wrapper file
echo "Restoring custom files..."
cp /tmp/client_wrapper.go.bak internal/client_wrapper.go

echo "Fixing generated code issues..."

# The contract carries contents as a plain (nullable) string, so the generator
# emits no format:binary types any more and the old hand-written Contents /
# BinaryVectorBatchContentsInner models and the os.File rewrite of
# GetResultItem are gone. Fail loudly if format:binary ever comes back rather
# than shipping *os.File in a model.
if grep -l 'os\.File' internal/model_*.go 2>/dev/null; then
    echo "Error: a generated model uses *os.File (format:binary in the spec); contents must be UTF-8 strings"
    exit 1
fi

# Fix DisallowUnknownFields - server may return extra fields not in OpenAPI spec
# This allows the client to accept responses with additional fields
echo "Removing strict field checking..."
for f in internal/model_*.go; do
    sed -i '' 's/decoder.DisallowUnknownFields()//g' "$f"
done
if grep -l 'DisallowUnknownFields' internal/model_*.go; then
    echo "Error: strict field checking left in the models above"
    exit 1
fi

# Debug logging dumps the full request/response, leaking the X-API-Key header,
# request bodies (index keys), and response bodies (minted user keys). Log only
# method/path/status instead (CodeQL go/clear-text-logging).
echo "Stripping sensitive data from debug logging..."
sed -i '' 's|dump, err := httputil.DumpRequestOut(request, true)|dump, err := []byte(fmt.Sprintf("%s %s", request.Method, request.URL.Path)), error(nil)|' internal/client.go
sed -i '' 's|dump, err := httputil.DumpResponse(resp, true)|dump, err := []byte(resp.Status), error(nil)|' internal/client.go
sed -i '' '\|"net/http/httputil"|d' internal/client.go
if grep -q 'httputil\.Dump' internal/client.go; then
    echo "Error: internal/client.go still dumps full requests/responses in debug logging"
    exit 1
fi

# Clean up extra generated files
echo "Cleaning up extra files..."
rm -rf internal/docs internal/test internal/api internal/.openapi-generator
rm -f internal/.travis.yml internal/git_push.sh internal/.gitignore internal/README.md internal/go.mod internal/go.sum

# Test build
echo "Testing build..."
go mod tidy
if go build ./...; then
    echo "Build successful!"
else
    echo "Build failed - please check for errors"
    exit 1
fi

echo ""
echo "Go OpenAPI client updated successfully!"

# Extension source + build script.
share_dir := "share"

bin      := "bin/llmvet"
web_dir  := "web"
dist_dir := "internal/assets/dist"
ldflags  := env_var_or_default("LDFLAGS", "")

default: build

# Build the frontend bundle into the directory that internal/assets embeds.
web:
    cd {{web_dir}} && npm install && npm run build

# internal/assets embeds the vite output via //go:embed, which fails at
# compile time if the dist/ directory is empty, so `web` runs first.

# Compile bin/llmvet with the embedded frontend bundle.
build: web
    go build '-ldflags={{ldflags}}' -o {{bin}} ./cmd/llmvet

# Output: one dir per runtime under share/dist/extensions/<runtime>/llmvet/ —
# copy it into the host's extensions/ folder (e.g. ~/.omp/agent/extensions/)
# for auto-discovery.

# Package self-contained llmvet extensions for pi and oh-my-pi.
extensions:
    cd {{share_dir}} && npm install && npm run build

# Rebuild the sample data of `llmvet serve --demo` from
# open-design/review-data.js.
demo-data:
    node scripts/demo-data.mjs

test:
    go test ./...
    cd {{share_dir}} && npm test

# Depends on `web` the same way `build` does.

# Vet and test the Go code.
check: web
    go vet ./...
    go test ./...
    cd {{share_dir}} && npm test

clean:
    rm -rf bin {{dist_dir}} {{share_dir}}/node_modules {{share_dir}}/dist

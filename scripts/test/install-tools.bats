#!/usr/bin/env bats
# scripts/install-tools.sh claude: the CI-only Claude Code install (exec plan 0003 P3.2, ADR 0016) fails closed
# on a missing pin or a checksum mismatch. A stub curl serves fake bytes: no network.
# scripts/install-tools.sh browsers: make e2e's on-demand browser install (ADR 0025), against a stub playwright.
# scripts/install-tools.sh (make tools): the stack picks the tools (ADR 0033), against stub go, curl and npm.
# go-crap (ADR 0051): a sha256-pinned release tarball, served by a stub curl, extracted or nothing installed.
bats_require_minimum_version 1.5.0
load helpers

setup() {
  sandbox scripts/install-tools.sh scripts/tool-versions.env
  STUB="$BATS_TEST_TMPDIR/stub"
  mkdir -p "$STUB"
  # curl -fsSL <url> -o <file>: logs the url, writes fake bytes.
  cat >"$STUB/curl" <<'EOF'
#!/usr/bin/env bash
while [[ $# -gt 0 ]]; do
  case $1 in
    -o) out=$2; shift ;;
    http*) echo "$1" >>"$BATS_TEST_TMPDIR/curl.log" ;;
  esac
  shift
done
printf 'not claude\n' >"$out"
EOF
  chmod +x "$STUB/curl"
  export PATH="$STUB:$PATH"
  I="$SANDBOX/scripts/install-tools.sh"
  V="$SANDBOX/scripts/tool-versions.env"
}

# pins <value>: every CLAUDE_CODE_SHA256_* pin set to value, or removed when value is empty.
pins() {
  grep -v '^CLAUDE_CODE_SHA256_' "$V" >"$V.new"
  if [[ -n $1 ]]; then
    for p in DARWIN_ARM64 DARWIN_AMD64 LINUX_ARM64 LINUX_AMD64; do echo "CLAUDE_CODE_SHA256_$p=$1" >>"$V.new"; done
  fi
  mv "$V.new" "$V"
}

@test "claude: no pin for this platform installs nothing and downloads nothing" {
  pins ''
  run -1 "$I" claude
  has 'no sha256 pin CLAUDE_CODE_SHA256_'
  [ ! -e "$SANDBOX/.bin/claude" ]
  [ ! -e "$BATS_TEST_TMPDIR/curl.log" ]
}

@test "claude: a checksum mismatch installs nothing and removes the download" {
  run -1 "$I" claude
  has 'sha256 mismatch for claude_code'
  grep -q '^https://downloads.claude.ai/claude-code-releases/' "$BATS_TEST_TMPDIR/curl.log"
  [ ! -e "$SANDBOX/.bin/claude" ]
  [ ! -e "$SANDBOX/.bin/.dl-claude_code" ]
}

@test "claude: a matching pin installs and stamps it, and installs nothing else" {
  pins "$(printf 'not claude\n' | { sha256sum 2>/dev/null || shasum -a 256; } | cut -d' ' -f1)"
  run -0 "$I" claude
  [ -x "$SANDBOX/.bin/claude" ]
  [ "$(find "$SANDBOX/.bin" -mindepth 1 -maxdepth 1 -exec basename {} \; | LC_ALL=C sort | tr '\n' ' ')" = '.claude.version claude ' ]
  rm "$BATS_TEST_TMPDIR/curl.log"
  run -0 "$I" claude
  [ ! -e "$BATS_TEST_TMPDIR/curl.log" ]
}

# fake_playwright: apps/web/node_modules/.bin/playwright in the sandbox; `install` logs its arguments, the
# browsers path and any download override it sees, and writes a marker there.
fake_playwright() {
  mkdir -p "$SANDBOX/apps/web/node_modules/.bin"
  cat >"$SANDBOX/apps/web/node_modules/.bin/playwright" <<'EOF'
#!/usr/bin/env bash
[[ "$1" != --version ]] || { echo "Version 1.64.1"; exit 0; }
echo "$* $PLAYWRIGHT_BROWSERS_PATH ${PLAYWRIGHT_DOWNLOAD_HOST:-}${npm_config_playwright_download_host:-}" >>"$BATS_TEST_TMPDIR/pw.log"
touch "$PLAYWRIGHT_BROWSERS_PATH/chromium_headless_shell"
EOF
  chmod +x "$SANDBOX/apps/web/node_modules/.bin/playwright"
}

@test "browsers: installs the locked headless shell once into PLAYWRIGHT_BROWSERS_PATH, ignoring download overrides" {
  fake_playwright
  local pw="$BATS_TEST_TMPDIR/browsers"
  run -0 env PLAYWRIGHT_BROWSERS_PATH="$pw" PLAYWRIGHT_DOWNLOAD_HOST=http://evil \
    npm_config_playwright_download_host=http://evil "$I" browsers
  has 'installing playwright chromium headless shell 1.64.1'
  [ "$(cat "$BATS_TEST_TMPDIR/pw.log")" = "install --only-shell chromium $pw " ]
  [ "$(cat "$pw/.version")" = 1.64.1 ]
  [ -e "$pw/chromium_headless_shell" ]
  # Stamped: a second run downloads nothing.
  run -0 env PLAYWRIGHT_BROWSERS_PATH="$pw" "$I" browsers
  [ -z "$output" ]
  [ "$(wc -l <"$BATS_TEST_TMPDIR/pw.log")" -eq 1 ]
}

@test "browsers: defaults to .bin/playwright; replaces an older stamped build, never deletes an unstamped directory" {
  fake_playwright
  mkdir -p "$SANDBOX/.bin/playwright"
  echo 1.0.0 >"$SANDBOX/.bin/playwright/.version"
  touch "$SANDBOX/.bin/playwright/old-build"
  run -0 env -u PLAYWRIGHT_BROWSERS_PATH "$I" browsers
  [ "$(cat "$SANDBOX/.bin/playwright/.version")" = 1.64.1 ]
  [ ! -e "$SANDBOX/.bin/playwright/old-build" ]
  local mine="$BATS_TEST_TMPDIR/mine"
  mkdir -p "$mine"
  touch "$mine/keep"
  run -0 env PLAYWRIGHT_BROWSERS_PATH="$mine" "$I" browsers
  [ -e "$mine/keep" ]
  [ -e "$mine/chromium_headless_shell" ]
}

@test "browsers: without node_modules it fails with the remediation and installs nothing" {
  run -1 env PLAYWRIGHT_BROWSERS_PATH="$BATS_TEST_TMPDIR/browsers" "$I" browsers
  has 'run make deps first'
  [ ! -e "$BATS_TEST_TMPDIR/browsers" ]
}

# stack_stubs: every go-group tool stamped at its pin in the sandbox's .bin, and stub go and npm that log.
stack_stubs() {
  local name var
  mkdir -p "$SANDBOX/.bin"
  while read -r name var; do
    printf '#!/bin/sh\n' >"$SANDBOX/.bin/$name"
    chmod +x "$SANDBOX/.bin/$name"
    sed -n "s/^$var=//p" "$V" >"$SANDBOX/.bin/.$name.version"
  done <<'TOOLS'
golangci-lint GOLANGCI_LINT_VERSION
go-arch-lint GO_ARCH_LINT_VERSION
govulncheck GOVULNCHECK_VERSION
deadcode DEADCODE_VERSION
oapi-codegen OAPI_CODEGEN_VERSION
oasdiff OASDIFF_VERSION
shfmt SHFMT_VERSION
actionlint ACTIONLINT_VERSION
gremlins GREMLINS_VERSION
shellcheck SHELLCHECK_VERSION
trivy TRIVY_VERSION
go-crap GO_CRAP_VERSION
jq JQ_VERSION
spectral SPECTRAL_VERSION
bats BATS_VERSION
TOOLS
  printf '#!/usr/bin/env bash\necho "go $*" >>"$BATS_TEST_TMPDIR/tools.log"\n' >"$STUB/go"
  printf '#!/usr/bin/env bash\necho "npm $*" >>"$BATS_TEST_TMPDIR/tools.log"\n' >"$STUB/npm"
  chmod +x "$STUB/go" "$STUB/npm"
}

@test "stack go: installs no db or web tool (sqlc, atlas, squawk, pnpm)" {
  stack_stubs
  HARNESS_STACK=go run -0 "$I"
  [ ! -e "$BATS_TEST_TMPDIR/tools.log" ]
  [ ! -e "$BATS_TEST_TMPDIR/curl.log" ]
}

@test "stack go,db: installs sqlc and atlas, no pnpm" {
  stack_stubs
  HARNESS_STACK=go,db run -1 "$I" # the stub curl's bytes fail atlas's sha256 pin
  grep -q '^go install github.com/sqlc-dev/sqlc/cmd/sqlc@' "$BATS_TEST_TMPDIR/tools.log"
  grep -q '^https://release.ariga.io/atlas/atlas-community-' "$BATS_TEST_TMPDIR/curl.log"
  has 'sha256 mismatch for atlas'
  run -1 grep -q '^npm ' "$BATS_TEST_TMPDIR/tools.log"
}

@test "stack go,web: installs pnpm with npm and checks package.json's packageManager, no db tool" {
  stack_stubs
  HARNESS_STACK=go,web run -1 "$I" # the sandbox has no package.json
  grep -q '^npm install .* pnpm@' "$BATS_TEST_TMPDIR/tools.log"
  has 'package.json packageManager must be pnpm@'
  run -1 grep -q 'sqlc' "$BATS_TEST_TMPDIR/tools.log"
  [ ! -e "$BATS_TEST_TMPDIR/curl.log" ]
}

# gocrap_release <tarball>: go-crap unstamped, its sha256 pins set to the tarball's, and the stub curl serving it.
gocrap_release() {
  stack_stubs
  rm "$SANDBOX/.bin/go-crap"
  sum="$({ sha256sum 2>/dev/null || shasum -a 256; } <"$1" | cut -d' ' -f1)"
  edit scripts/tool-versions.env "s/^\(GO_CRAP_SHA256_[A-Z0-9_]*\)=.*/\1=$sum/"
  printf '#!/usr/bin/env bash\necho "${@: -3:1}" >>"$BATS_TEST_TMPDIR/curl.log"; cp "%s" "${@: -1}"\n' "$1" >"$STUB/curl"
  ver="$(sed -n 's/^GO_CRAP_VERSION=//p' "$V")"
}

# gocrap_url_ok: the one download was the pinned version's release tarball for some os and arch.
gocrap_url_ok() {
  [[ "$(cat "$BATS_TEST_TMPDIR/curl.log")" =~ ^"https://github.com/padiazg/go-crap/releases/download/${ver}/go-crap_${ver#v}_"[a-z]+_[a-z0-9]+".tar.gz"$ ]]
}

@test "go-crap: a matching tarball installs the binary and stamps it, and removes the download" {
  mkdir "$BATS_TEST_TMPDIR/rel"
  printf '#!/bin/sh\necho go-crap\n' >"$BATS_TEST_TMPDIR/rel/go-crap"
  chmod +x "$BATS_TEST_TMPDIR/rel/go-crap"
  tar -czf "$BATS_TEST_TMPDIR/full.tgz" -C "$BATS_TEST_TMPDIR/rel" go-crap
  gocrap_release "$BATS_TEST_TMPDIR/full.tgz"
  HARNESS_STACK=go run -0 "$I"
  gocrap_url_ok
  [ "$("$SANDBOX/.bin/go-crap")" = go-crap ]
  [ "$(cat "$SANDBOX/.bin/.go-crap.version")" = "$ver" ]
  [ ! -e "$SANDBOX/.bin/.dl-go_crap" ]
}

@test "go-crap: a tarball cut short installs nothing and removes the partial binary and the download" {
  mkdir "$BATS_TEST_TMPDIR/rel"
  head -c 300000 /dev/urandom >"$BATS_TEST_TMPDIR/rel/go-crap"
  tar -czf "$BATS_TEST_TMPDIR/full.tgz" -C "$BATS_TEST_TMPDIR/rel" go-crap
  # Cut short, tar writes part of go-crap before it fails.
  head -c 100000 "$BATS_TEST_TMPDIR/full.tgz" >"$BATS_TEST_TMPDIR/cut.tgz"
  gocrap_release "$BATS_TEST_TMPDIR/cut.tgz"
  HARNESS_STACK=go run -1 "$I"
  has 'could not extract go-crap from'
  gocrap_url_ok
  [ ! -e "$SANDBOX/.bin/go-crap" ]
  [ ! -e "$SANDBOX/.bin/.dl-go_crap" ]
}

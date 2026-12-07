#!/usr/bin/env bash
# PostToolUse hook (Edit/Write/MultiEdit): runs the cheapest sensor for the file just changed.
#
#   .claude/hooks/fast-check.sh [file]     (no argument: reads the hook JSON on stdin, tool_input.file_path)
#
# Silent and exit 0 when the file is fine or no sensor applies. On failure prints the sensor output and the
# rule's remediation (scripts/harness/run.sh) to stderr and exits 2, which Claude Code feeds back to the
# agent; when .bin/harness itself is missing or fails, it prints how to rebuild it instead of a remediation.
# `make check` remains the full gate; this only shortens the feedback loop.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck source=../../scripts/harness/timing.sh
source "$ROOT/scripts/harness/timing.sh" 2>/dev/null && harness_time_exit hook fast-check
cd "$ROOT" || exit 0
# shellcheck source=../../scripts/tool-versions.env
source scripts/tool-versions.env
export GOTOOLCHAIN="$GO_TOOLCHAIN" PATH="$ROOT/.bin:$ROOT/node_modules/.bin:$PATH"
export HARNESS_SCOPE=fast-check # tags the timings of the sensors below
RUN=scripts/harness/run.sh

fail() {
  echo "fast-check: $*" >&2
  exit 2
}
bootstrap() {
  # shellcheck source=../../scripts/harness/hook-bootstrap.sh
  source scripts/harness/hook-bootstrap.sh || fail "scripts/harness/hook-bootstrap.sh is missing; restore it from git"
}

file="${1:-}"
if [[ -z "$file" ]]; then
  [[ -x .bin/harness ]] || {
    bootstrap
    harness_missing fast-check
  }
  file="$(.bin/harness hook-input target 2>/dev/null)"
fi
[[ -n "$file" ]] || exit 0
file="${file#"$ROOT"/}"
[[ "$file" != /* && -f "$file" ]] || exit 0 # outside the repo, or deleted

check() { "$@" || exit 2; } # run.sh already printed the details to stderr
# A sensor in .bin/harness. Exit 0: clean. 1: a finding; run.sh printed it with the rule's remediation.
# Anything else is no finding: the binary is missing (127, only reachable with a file argument, which skips the
# check above), cannot run (126), is older than this hook (64 or its usage text, ADR 0045) or failed. run.sh's
# rule, remediation and docs lines would then point at the edit, so they are dropped; harness_stale prints the rest
# (nothing for a missing binary) and the rebuild hint. Without run.sh's box, run.sh itself did not run.
harness_check() { # <sensor> <rules> <subcommand>
  local rc=0 out
  out="$($RUN "$1" "$2" -- .bin/harness "$3" . 2>&1)" || rc=$?
  if ((rc <= 1)); then
    [[ -z "$out" ]] || printf '%s\n' "$out" >&2
  elif [[ $'\n'"$out" != *$'\n''✗ sensor '* ]]; then
    fail "$RUN cannot run (exit $rc): $out; restore it from git"
  else
    [[ $rc != 127 || -e .bin/harness ]] || out=""
    bootstrap
    harness_stale fast-check "$rc" "$(grep -Ev '^(rule|remediation|docs): ' <<<"$out")" >&2
  fi
  ((rc == 0)) || exit 2
}

case "$file" in
  scripts/harness/fixtures/*/files/*) ;;        # deliberate violations
  .specify/scripts/* | .specify/templates/*) ;; # vendored spec-kit (ADR 0011): replaced on upgrade, not linted

  *.gen.go | apps/api/internal/*/store/*.go | packages/api-client/src/gen/* | docs/generated/*)
    fail "$file is generated (rules.md#gen-up-to-date). Revert the edit, change the source (api/openapi.yaml, apps/api/db/queries, apps/api/db/migrations) and run \`make gen\`."
    ;;

  apps/api/tools/analyzers/*.go)
    check $RUN analyzer-tests go-tests-pass --dir apps/api/tools/analyzers -- go vet ./...
    ;;

  apps/api/tools/harness/*.go)
    check $RUN harness-tests go-tests-pass --dir apps/api/tools/harness -- go vet ./...
    ;;

  apps/api/*.go)
    pkg="./$(dirname "${file#apps/api/}")/"
    check $RUN golangci-lint go-no-root-context,go-db-only-in-store,go-http-only-in-api,go-domain-isolation,go-format \
      --dir apps/api -- ../../.bin/golangci-lint-custom run --allow-serial-runners "$pkg" # waits for make check's run (Makefile)
    ;;

  apps/api/db/migrations/*.sql)
    # Rehashing atlas.sum after editing an applied migration would hide the edit from gen-check.
    harness_check migrations db-append-only-migrations migrations-append-only
    (cd apps/api && atlas migrate hash --env local) || fail "atlas migrate hash failed"
    [[ -x .bin/squawk ]] || fail "squawk is missing from .bin: run \`make setup\`."
    harness_check squawk db-safe-locking squawk
    if docker info >/dev/null 2>&1; then
      check $RUN atlas-lint db-no-destructive-migration,db-backward-compatible-migration --dir apps/api -- \
        atlas migrate lint --env local --latest 1
    fi
    ;;

  apps/api/db/queries/*.sql | apps/api/sqlc.yaml)
    check $RUN sqlc gen-up-to-date --dir apps/api -- sqlc compile
    ;;

  api/openapi.yaml)
    check $RUN spectral api-kebab-case-paths,api-camel-case-properties,api-operation-metadata,api-documented-errors,api-errors-problem-json \
      -- spectral lint api/openapi.yaml --ruleset .spectral.yaml --fail-severity=warn --quiet
    ;;

  apps/*.ts | apps/*.tsx | packages/*.ts | packages/*.tsx | apps/*.js | apps/*.mjs | packages/*.js | packages/*.mjs)
    # The file only. No tsc: it checks the whole package (NFR-H2, exec plan 0002); make check typechecks.
    check $RUN eslint web-no-direct-http,web-domain-pure,web-lint -- eslint --max-warnings=0 "$file"
    ;;

  *.swift)
    # Like make lint-ios and fmt-check-ios: Swift under PRODUCT_GLOBS or WEB_GLOBS (file-sensors.sh), ios in
    # STACK, on macOS (the tools are macOS only, ADR 0043), where a missing tool blocks rather than passes.
    # shellcheck source=../../scripts/harness/file-sensors.sh
    source scripts/harness/file-sensors.sh || exit 2
    kind="$(harness_file_kind "$file")"
    [[ "$kind" != generated ]] ||
      fail "$file is generated (GENERATED_GLOBS in scripts/harness/layout.env, rules.md#gen-up-to-date). Revert the edit, change its source and run \`make gen\`."
    [[ "$kind" == swift ]] && harness_stack_has ios || exit 0
    [[ "$(uname -s)" == Darwin ]] || exit 0
    [[ -x .bin/swiftlint && -x .bin/swift-format ]] ||
      fail "SwiftLint or swift-format is missing from .bin: run \`make setup\` (ADR 0043)."
    check $RUN swiftlint ios-lint,code-function-length,code-complexity,code-parameters,code-file-length \
      -- scripts/harness/swiftlint.sh "$file"
    check $RUN swift-format ios-format -- scripts/harness/swift-format.sh "$file"
    ;;

  *.sh | *.bash | *.bats)
    check $RUN shellcheck sh-shellcheck -- shellcheck -f gcc "$file"
    check $RUN shfmt sh-format -- shfmt -d "$file"
    ;;

  *.md)
    harness_check check-links docs-links-resolve,docs-claude-imports-agents check-links
    ;;
esac
exit 0

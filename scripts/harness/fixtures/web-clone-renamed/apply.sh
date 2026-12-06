#!/usr/bin/env bash
# Runs in the repo copy: a handler in apps/web copied into packages/domain with its parameter and local renamed.
# jscpd compares tokens, names included, so the copy is found on the stretch between the renamed names.
set -euo pipefail
cat >apps/web/src/handle.ts <<'TS'
export function handle(query: Map<string, string>): { status: number; body: string } {
  const name = query.get('name');
  if (!name) {
    return { status: 400, body: 'name is required' };
  }
  return { status: 200, body: JSON.stringify({ name }) };
}
TS
cat >packages/domain/src/serve.ts <<'TS'
export function serve(params: Map<string, string>): { status: number; body: string } {
  const who = params.get('name');
  if (!who) {
    return { status: 400, body: 'name is required' };
  }
  return { status: 200, body: JSON.stringify({ name: who }) };
}
TS

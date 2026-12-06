import react from '@vitejs/plugin-react';
import { defineConfig } from 'vitest/config';

// Vitest reads this file instead of vite.config.ts, which holds the dev server only.
export default defineConfig({
  plugins: [react()],
  test: {
    environment: 'node',
    // `pnpm coverage` (make coverage): scripts/harness/coverage.sh sets the provider and reporter. Include every
    // source file, so a file no test imports counts as uncovered instead of missing (test files are excluded by
    // Vitest's default). No `thresholds`: the percentage is a trend, not a gate
    // (docs/adr/0020-test-coverage-is-a-trend.md); `make crap` gates per function (docs/adr/0051-crap-and-mutation-gates.md).
    coverage: { include: ['src/**'] },
  },
});

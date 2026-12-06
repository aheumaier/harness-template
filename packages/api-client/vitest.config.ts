import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    environment: 'node',
    // Coverage and CRAP measure only hand-written source: src/gen/** is generated (`make gen`), as in
    // scripts/harness/coverage.sh's Go filter. Every other source file counts, imported by a test or not.
    coverage: { include: ['src/**'], exclude: ['src/gen/**'] },
  },
});

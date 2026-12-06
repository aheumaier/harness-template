// JavaScript, not TypeScript: vitest/config's types bring in Node's globals, which src/ must not see
// (packages/domain is pure TS, no Node or browser APIs).
import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    environment: 'node',
    // No test files yet: make crap still writes coverage, so an untested function scores at 0% instead of passing.
    passWithNoTests: true,
    // Coverage and CRAP measure every source file, imported by a test or not.
    coverage: { include: ['src/**'] },
  },
});

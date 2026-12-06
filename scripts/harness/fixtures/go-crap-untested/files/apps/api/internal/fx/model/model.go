// Package model is a selftest fixture: one function its test covers and one of complexity 3 no test runs.
package model

// FixtureTested is what the package's test runs, so the package is judged in make check.
func FixtureTested(a int) int { return a + 1 }

// FixtureUntested has two branches and no test: cyclomatic complexity 3 at 0% coverage, so CRAP 12.
func FixtureUntested(a, b int) int {
	if a > b {
		return a
	}
	if a < 0 {
		return -a
	}
	return b
}

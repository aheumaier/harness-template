package main

// fixtureUntested is a selftest fixture: complexity 3, no test runs it, so CRAP 12.
func fixtureUntested(a, b bool) int {
	if a {
		return 1
	}
	if b {
		return 2
	}
	return 0
}

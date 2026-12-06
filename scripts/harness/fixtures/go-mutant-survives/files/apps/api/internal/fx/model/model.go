// Package model is a selftest fixture: a function whose test misses its bound.
package model

// FixtureAdult reports whether age is 18 or more.
func FixtureAdult(age int) bool {
	return age > 17
}

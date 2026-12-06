// Package model is a selftest fixture: one fully tested function too complex for CRAP 10.
package model

// FixtureCrap has ten cases and a default: cyclomatic complexity 11, so CRAP 11 even at full coverage.
func FixtureCrap(a int) int {
	switch a {
	case 1:
		return 10
	case 2:
		return 20
	case 3:
		return 30
	case 4:
		return 40
	case 5:
		return 50
	case 6:
		return 60
	case 7:
		return 70
	case 8:
		return 80
	case 9:
		return 90
	case 10:
		return 100
	default:
		return 0
	}
}

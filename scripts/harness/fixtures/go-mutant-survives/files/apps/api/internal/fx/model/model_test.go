package model

import "testing"

// The test checks ages far from the bound, so 17 against 18 is never asked.
func TestFixtureAdult(t *testing.T) {
	if !FixtureAdult(30) || FixtureAdult(5) {
		t.Error("FixtureAdult is wrong for 30 or 5")
	}
}

package model

import "testing"

func TestFixtureCrap(t *testing.T) {
	for a := range 11 {
		if got, want := FixtureCrap(a), 10*a; got != want {
			t.Errorf("FixtureCrap(%d) = %d, want %d", a, got, want)
		}
	}
}

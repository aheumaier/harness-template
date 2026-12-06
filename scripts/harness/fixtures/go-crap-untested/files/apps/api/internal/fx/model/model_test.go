package model

import "testing"

func TestFixtureTested(t *testing.T) {
	if got := FixtureTested(1); got != 2 {
		t.Errorf("FixtureTested(1) = %d, want 2", got)
	}
}

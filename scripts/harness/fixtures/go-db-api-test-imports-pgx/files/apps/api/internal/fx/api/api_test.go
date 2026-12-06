package api

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestRow(t *testing.T) {
	if (pgtype.Text{String: "x", Valid: true}).String != "x" {
		t.Fatal("unexpected")
	}
}

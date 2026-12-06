// Package service violates go-db-only-in-store with a SQL type.
package service

import "github.com/jackc/pgx/v5/pgtype"

// Name leaks a pgx type into the service.
func Name(t pgtype.Text) string { return t.String }

// Package repo sits under service/ and violates go-db-only-in-store with pgx.
package repo

import "github.com/jackc/pgx/v5/pgxpool"

// Stat reads the pool inside the service tree.
func Stat(p *pgxpool.Pool) int32 { return p.Stat().TotalConns() }

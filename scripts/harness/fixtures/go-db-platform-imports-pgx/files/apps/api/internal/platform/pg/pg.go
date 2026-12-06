// Package pg violates go-db-only-in-store: only platform/db may import pgx.
package pg

import "github.com/jackc/pgx/v5/pgxpool"

// Pool hides the pgx pool from the platform/db deny.
type Pool = pgxpool.Pool

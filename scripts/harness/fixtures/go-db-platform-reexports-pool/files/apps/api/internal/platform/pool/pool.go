// Package pool re-exports the database pool.
package pool

import "github.com/aheumaier/harness-template/apps/api/internal/platform/db"

// Pool is the shared pool under another name.
type Pool = db.Pool

// Package api violates go-db-only-in-store through platform/db.
package api

import "github.com/aheumaier/harness-template/apps/api/internal/platform/db"

// Handler holds the pool instead of a service.
type Handler struct{ pool *db.Pool }

// Stat reads the pool from the api layer.
func (h *Handler) Stat() int32 { return h.pool.Stat().TotalConns() }

// Package service violates go-db-only-in-store through platform/db.
package service

import "github.com/aheumaier/harness-template/apps/api/internal/platform/db"

// Service holds the pool instead of a port.
type Service struct{ pool *db.Pool }

// Stat reads the pool from the service layer.
func (s *Service) Stat() int32 { return s.pool.Stat().TotalConns() }

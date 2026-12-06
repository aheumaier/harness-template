// Package repo violates go-db-only-in-store with database/sql.
package repo

import "database/sql"

// Ping talks to the database through database/sql.
func Ping(db *sql.DB) error { return db.Ping() }

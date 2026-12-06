package repo

import "example/internal/foo/store" // allowed: own store

var _ = store.S

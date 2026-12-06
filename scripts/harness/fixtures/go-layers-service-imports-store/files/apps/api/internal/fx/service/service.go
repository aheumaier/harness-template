// Package service violates go-layers by importing the store layer.
package service

import "github.com/aheumaier/harness-template/apps/api/internal/fx/store"

// Count reads the store directly instead of through a port.
func Count() int { return store.Count() }

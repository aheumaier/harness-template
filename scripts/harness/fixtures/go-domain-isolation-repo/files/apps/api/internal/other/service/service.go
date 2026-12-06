// Package service violates go-domain-isolation.
package service

import "github.com/aheumaier/harness-template/apps/api/internal/fx/repo"

// Count reads another domain's repo directly.
func Count() int { return repo.Count() }

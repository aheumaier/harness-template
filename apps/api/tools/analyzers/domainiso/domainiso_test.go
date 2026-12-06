package domainiso_test

import (
	"path/filepath"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/aheumaier/harness-template/apps/api/tools/analyzers/domainiso"
)

func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), domainiso.Analyzer, "example/internal/foo/service", "example/internal/foo/repo",
		"example/internal/foo/api/internal/bar/service")
}

// A module path that contains the layer directory must not put every package into one domain.
func TestAnalyzerModulePathWithLayerDir(t *testing.T) {
	analysistest.Run(t, filepath.Join(analysistest.TestData(), "mod"), domainiso.Analyzer, "./internal/foo/service")
}

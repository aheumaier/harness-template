package telemetry

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
)

// The stdout exporter writes to os.Stdout as it is when Setup runs (tracerProvider); no test here runs in parallel.
func TestSetup_StdoutTracesPrintsSpans(t *testing.T) {
	restoreGlobals(t)
	out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = out
	t.Cleanup(func() { os.Stdout = stdout })

	tel, err := Setup(t.Context(), Config{Traces: ExporterStdout}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	_, span := otel.Tracer("test").Start(t.Context(), "op")
	span.End()
	if err := shutdown(t, tel, time.Second); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out.Name()); err != nil || !strings.Contains(string(got), `"Name": "op"`) {
		t.Errorf("stdout got %q (%v), want the span op", got, err)
	}
}

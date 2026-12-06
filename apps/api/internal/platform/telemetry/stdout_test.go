package telemetry

import (
	"log/slog"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
)

func TestSetup_StdoutTraces(t *testing.T) {
	restoreGlobals(t)
	tp := otel.GetTracerProvider()
	tel, err := Setup(t.Context(), Config{Traces: ExporterStdout}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(t, tel, time.Second); err != nil {
		t.Error(err)
	}
	if otel.GetTracerProvider() == tp {
		t.Error("Setup did not install its tracer provider")
	}
}

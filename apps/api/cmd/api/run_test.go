package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aheumaier/harness-template/apps/api/internal/platform/auth"
)

// run fails at startup, before it listens, on a bad configuration or an unparseable DATABASE_URL.
func TestRun_FailsAtStartup(t *testing.T) {
	keepGlobals(t)
	valid := map[string]string{"HTTP_ADDR": "127.0.0.1:0", "DATABASE_URL": "postgres://%zz", "AUTH_MODE": auth.ModeDevStub}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"missing env":      {map[string]string{}, "missing required env var HTTP_ADDR"},
		"unknown auth":     {map[string]string{"HTTP_ADDR": "127.0.0.1:0", "DATABASE_URL": "postgres://x", "AUTH_MODE": "oidc"}, `auth: mode "oidc" not implemented`},
		"bad database url": {valid, "db: parse config"},
	} {
		t.Run(name, func(t *testing.T) {
			err := run(t.Context(), func(k string) string { return tc.env[k] })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run: got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// listenAndServe serves until its context is done, then shuts down cleanly; a listen error is returned.
func TestListenAndServe(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	t.Run("serves until ctx is done", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
		go func() {
			done <- listenAndServe(ctx, &http.Server{Addr: addr, Handler: ok, ReadHeaderTimeout: time.Second}, log)
		}()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		var res *http.Response
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if res, err = http.DefaultClient.Do(req); err == nil {
				break
			}
		}
		if err != nil {
			t.Fatalf("server never answered: %v", err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusTeapot {
			t.Fatalf("status %d, want %d", res.StatusCode, http.StatusTeapot)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("listenAndServe after cancel: %v", err)
		}
	})
	t.Run("returns the listen error", func(t *testing.T) {
		if err := listenAndServe(t.Context(), &http.Server{Addr: "127.0.0.1:-1", ReadHeaderTimeout: time.Second}, log); err == nil {
			t.Fatal("want the listen error, got nil")
		}
	})
}

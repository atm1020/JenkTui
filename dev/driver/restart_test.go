package driver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestartRejectsUninitializedAndCanceledSession(t *testing.T) {
	t.Parallel()

	s, err := NewSession(Config{
		JenkinsURL:   "http://127.0.0.1:18080",
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
	}, "uninit-restart")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	if _, err := s.Restart(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Restart on uninitialized session = %v, want ErrNotRunning", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Restart(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Restart with canceled ctx = %v, want context.Canceled", err)
	}
}

func TestRestartChecksJenkinsReachabilityWithoutMutatingConfig(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	stateRoot := t.TempDir()
	s, err := NewSession(Config{
		JenkinsURL:   srv.URL,
		StateRoot:    stateRoot,
		EvidenceRoot: t.TempDir(),
	}, "preserve-cfg")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	cfgDir := filepath.Join(s.HomeDir(), ".config", "JenkTui")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wantCfg := `{"theme":"Gruvbox"}`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(wantCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.StateDir(), "tmux.conf"), []byte(tmuxConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = s.Restart(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("expected HTTP 503 error from Restart, got %v", err)
	}

	gotCfg, readErr := os.ReadFile(filepath.Join(cfgDir, "config.json"))
	if readErr != nil {
		t.Fatalf("reading config.json: %v", readErr)
	}
	if string(gotCfg) != wantCfg {
		t.Fatalf("Restart modified config.json: got %q, want %q", string(gotCfg), wantCfg)
	}
}

func TestPanePIDRejectsNotRunning(t *testing.T) {
	t.Parallel()

	s, err := NewSession(Config{
		JenkinsURL:   "http://127.0.0.1:18080",
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
	}, "not-running-pid")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	if _, err := s.PanePID(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("PanePID on stopped session = %v, want ErrNotRunning", err)
	}
}

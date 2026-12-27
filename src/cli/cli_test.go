package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/serverconfig"
	"github.com/atm1020/jenktui/src/version"
)

func TestRunVersion(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer

	code := Run(context.Background(), []string{"version"}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit code = %d, want %d; stdout=%s stderr=%s", code, ExitOK, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}

	var got VersionOutput
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
	}
	if !got.OK || got.Version != version.Version || got.Full != version.Full() {
		t.Fatalf("version payload = %+v, want version=%q full=%q", got, version.Version, version.Full())
	}
}

func TestRunUsageErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
	}{
		{name: "no args", args: nil},
		{name: "unknown subcommand", args: []string{"bogus"}},
		{name: "version extra arg", args: []string{"version", "extra"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), tt.args, &stdout, &stderr)
			if code != ExitUsage {
				t.Fatalf("exit code = %d, want %d", code, ExitUsage)
			}
			var got ErrorOutput
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
			}
			if got.OK || got.Status != "usage_error" || got.Error.Code != "usage_error" {
				t.Fatalf("unexpected error output: %+v", got)
			}
		})
	}
}

func TestRunHelp(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--help"}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit code = %d, want %d", code, ExitOK)
	}
	if !strings.Contains(stderr.String(), "jenktui-cli trigger") {
		t.Fatalf("help output missing usage: %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "jenktui-cli abort") {
		t.Fatalf("help output missing abort usage: %q", stderr.String())
	}
}

func TestResolveSettings(t *testing.T) {
	t.Parallel()
	oneServer := []serverconfig.ServerConfig{
		{
			ID:         "local",
			Name:       "Local",
			JenkinsURL: "http://127.0.0.1:8080",
			Username:   "testuser",
			APIToken:   "test-token",
		},
	}
	twoServers := append(append([]serverconfig.ServerConfig(nil), oneServer...), serverconfig.ServerConfig{
		ID:         "second",
		Name:       "Second",
		JenkinsURL: "http://127.0.0.1:8081",
		Username:   "testuser",
		APIToken:   "test-token-2",
	})

	t.Run("no servers configured", func(t *testing.T) {
		t.Parallel()
		_, err := ResolveSettings(t.TempDir(), t.TempDir(), "")
		if err == nil || !strings.Contains(err.Error(), "no Jenkins servers configured") {
			t.Fatalf("err = %v, want no Jenkins servers configured", err)
		}
	})

	t.Run("single server with default timeout and read-only config dir", func(t *testing.T) {
		t.Parallel()
		cfgDir := t.TempDir()
		dataDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, oneServer); err != nil {
			t.Fatalf("save server config: %v", err)
		}

		got, err := ResolveSettings(cfgDir, dataDir, "")
		if err != nil {
			t.Fatalf("ResolveSettings error: %v", err)
		}
		if got.Server.ID != "local" || got.DataDir != dataDir || got.RequestTimeout != defaultRequestTimeout {
			t.Fatalf("got = %+v", got)
		}
		if _, err := os.Stat(filepath.Join(cfgDir, config.ConfigFileName)); !os.IsNotExist(err) {
			t.Fatalf("ResolveSettings should not create %s", config.ConfigFileName)
		}
	})

	t.Run("explicit server and configured timeout", func(t *testing.T) {
		t.Parallel()
		cfgDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, twoServers); err != nil {
			t.Fatalf("save server config: %v", err)
		}
		prefs := `{"last_server_id":"local","jenkins_request_timeout_seconds":42}`
		if err := os.WriteFile(filepath.Join(cfgDir, config.ConfigFileName), []byte(prefs), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}

		got, err := ResolveSettings(cfgDir, t.TempDir(), "second")
		if err != nil {
			t.Fatalf("ResolveSettings error: %v", err)
		}
		if got.Server.ID != "second" || got.RequestTimeout != 42*time.Second {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("falls back to last_server_id when multiple servers exist", func(t *testing.T) {
		t.Parallel()
		cfgDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, twoServers); err != nil {
			t.Fatalf("save server config: %v", err)
		}
		prefs := `{"last_server_id":"second"}`
		if err := os.WriteFile(filepath.Join(cfgDir, config.ConfigFileName), []byte(prefs), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}

		got, err := ResolveSettings(cfgDir, t.TempDir(), "")
		if err != nil {
			t.Fatalf("ResolveSettings error: %v", err)
		}
		if got.Server.ID != "second" {
			t.Fatalf("got server %q, want second", got.Server.ID)
		}
	})

	t.Run("ambiguous multiple servers without last_server_id", func(t *testing.T) {
		t.Parallel()
		cfgDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, twoServers); err != nil {
			t.Fatalf("save server config: %v", err)
		}

		_, err := ResolveSettings(cfgDir, t.TempDir(), "")
		if err == nil || !strings.Contains(err.Error(), "--server") {
			t.Fatalf("err = %v, want --server guidance", err)
		}
	})

	t.Run("unknown explicit server id", func(t *testing.T) {
		t.Parallel()
		cfgDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, oneServer); err != nil {
			t.Fatalf("save server config: %v", err)
		}

		_, err := ResolveSettings(cfgDir, t.TempDir(), "missing")
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("err = %v, want not found", err)
		}
	})
}

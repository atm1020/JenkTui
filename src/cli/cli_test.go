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

func TestResolveNoDB(t *testing.T) {
	t.Parallel()
	b := func(v bool) *bool { return &v }

	tests := []struct {
		name    string
		cfg     bool
		env     string
		flag    *bool
		want    bool
		wantErr bool
	}{
		{name: "all default", want: false},
		{name: "config enables no-db", cfg: true, want: true},
		{name: "empty env falls through to config", cfg: true, env: "", want: true},
		{name: "env true overrides config false", cfg: false, env: "true", want: true},
		{name: "env 1 overrides config false", cfg: false, env: "1", want: true},
		{name: "env false overrides config true", cfg: true, env: "false", want: false},
		{name: "env 0 overrides config true", cfg: true, env: "0", want: false},
		{name: "flag true overrides env false and config false", cfg: false, env: "false", flag: b(true), want: true},
		{name: "flag false overrides env true and config true", cfg: true, env: "true", flag: b(false), want: false},
		{name: "flag overrides invalid env", cfg: false, env: "not-a-bool", flag: b(true), want: true},
		{name: "invalid env returns error", cfg: false, env: "maybe", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveNoDB(tt.cfg, tt.env, tt.flag)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveSettingsNoDBSkipsDataDir(t *testing.T) {
	server := []serverconfig.ServerConfig{
		{
			ID:         "local",
			Name:       "Local",
			JenkinsURL: "http://127.0.0.1:8080",
			Username:   "testuser",
			APIToken:   "test-token",
		},
	}
	b := func(v bool) *bool { return &v }

	t.Run("config no_db true skips data dir", func(t *testing.T) {
		t.Setenv(EnvNoDB, "")
		cfgDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, server); err != nil {
			t.Fatalf("save server config: %v", err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, config.ConfigFileName), []byte(`{"no_db":true}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		called := false
		got, err := resolveSettings(cfgDir, "", nil, func() (string, error) {
			called = true
			return "/should-not-be-used", nil
		})
		if err != nil {
			t.Fatalf("resolveSettings error: %v", err)
		}
		if !got.NoDB || called || got.DataDir != "" {
			t.Fatalf("got=%+v called=%v, want NoDB=true called=false DataDir=\"\"", got, called)
		}
	})

	t.Run("env overrides config no_db false and skips data dir", func(t *testing.T) {
		t.Setenv(EnvNoDB, "1")
		cfgDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, server); err != nil {
			t.Fatalf("save server config: %v", err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, config.ConfigFileName), []byte(`{"no_db":false}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		called := false
		got, err := resolveSettings(cfgDir, "", nil, func() (string, error) {
			called = true
			return "/should-not-be-used", nil
		})
		if err != nil {
			t.Fatalf("resolveSettings error: %v", err)
		}
		if !got.NoDB || called {
			t.Fatalf("got=%+v called=%v, want NoDB=true called=false", got, called)
		}
	})

	t.Run("flag false overrides env true and config true and resolves data dir", func(t *testing.T) {
		t.Setenv(EnvNoDB, "true")
		cfgDir := t.TempDir()
		if err := serverconfig.Save(cfgDir, server); err != nil {
			t.Fatalf("save server config: %v", err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, config.ConfigFileName), []byte(`{"no_db":true}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		called := false
		got, err := resolveSettings(cfgDir, "", b(false), func() (string, error) {
			called = true
			return "/tmp/data", nil
		})
		if err != nil {
			t.Fatalf("resolveSettings error: %v", err)
		}
		if got.NoDB || !called || got.DataDir != "/tmp/data" {
			t.Fatalf("got=%+v called=%v, want NoDB=false called=true DataDir=/tmp/data", got, called)
		}
	})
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

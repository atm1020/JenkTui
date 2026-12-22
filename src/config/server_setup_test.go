package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/context"
)

func TestMissingOrEmptyServerConfigNeedsSetup(t *testing.T) {
	for _, contents := range []string{"missing", `{}`, `{"servers":[]}`, `{"jenkins_url":"","username":"","api_token":""}`} {
		t.Run(contents, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ServerConfigFileName)
			if contents != "missing" {
				if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			servers, err := LoadServerConfigs(dir)
			if err != nil || len(servers) != 0 {
				t.Fatal("missing or empty server configuration should start setup")
			}
			if contents == "missing" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("missing configuration must not create a template")
				}
			}
			if _, err := LoadServerConfig(dir); err == nil {
				t.Fatal("single-server API must not panic on empty configuration")
			}
		})
	}
}

func TestExistingConfigGetsSetupKeyDefaults(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte(`{"key_map":{"dialogs":{"server_selector":{"select":["space"]}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	keys := cfg.KeyMapConfig.Dialog
	if len(keys.ServerSelector.Select) != 1 || keys.ServerSelector.Select[0] != "space" {
		t.Fatal("custom selector binding was not preserved")
	}
	if len(keys.ServerSelector.Add) == 0 || len(keys.ServerSelector.Edit) == 0 || len(keys.ServerSelector.Delete) == 0 || len(keys.ServerSetup.Submit) == 0 || len(keys.ServerSetup.Close) == 0 {
		t.Fatal("existing config did not get setup defaults")
	}
}

func TestMalformedServerConfigIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ServerConfigFileName)
	original := []byte(`{"servers": broken}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadServerConfigs(dir); err == nil {
		t.Fatal("malformed configuration accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(original) {
		t.Fatal("malformed config overwritten")
	}
}

func TestDeleteServerConfig(t *testing.T) {
	t.Run("missing file and empty id return ErrServerNotFound without creating file", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := DeleteServerConfig(dir, "local"); !errors.Is(err, ErrServerNotFound) {
			t.Fatalf("missing file err = %v, want ErrServerNotFound", err)
		}
		if _, err := DeleteServerConfig(dir, ""); !errors.Is(err, ErrServerNotFound) {
			t.Fatalf("empty id err = %v, want ErrServerNotFound", err)
		}
		if _, err := os.Stat(filepath.Join(dir, ServerConfigFileName)); !os.IsNotExist(err) {
			t.Fatal("delete created server.json on missing config")
		}
	})

	t.Run("unknown id leaves file unchanged", func(t *testing.T) {
		dir := t.TempDir()
		initial := []context.ServerConfig{
			{ID: "a", Name: "Alpha", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-alpha"},
		}
		if err := SaveServerConfigs(dir, initial); err != nil {
			t.Fatal(err)
		}
		_, err := DeleteServerConfig(dir, "missing")
		if !errors.Is(err, ErrServerNotFound) {
			t.Fatalf("unknown id err = %v, want ErrServerNotFound", err)
		}
		if strings.Contains(err.Error(), "secret-alpha") {
			t.Fatalf("error leaked credential: %v", err)
		}
		got, err := LoadServerConfigs(dir)
		if err != nil || len(got) != 1 || got[0].ID != "a" || got[0].APIToken != "secret-alpha" {
			t.Fatalf("unexpected servers after failed delete: %+v, err=%v", got, err)
		}
	})

	t.Run("removes one server and preserves remaining credential with 0600 mode", func(t *testing.T) {
		dir := t.TempDir()
		initial := []context.ServerConfig{
			{ID: "a", Name: "Alpha", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-alpha"},
			{ID: "b", Name: "Beta", JenkinsURL: "http://localhost:8081", Username: "ops", APIToken: "secret-beta"},
		}
		if err := SaveServerConfigs(dir, initial); err != nil {
			t.Fatal(err)
		}
		remaining, err := DeleteServerConfig(dir, "a")
		if err != nil {
			t.Fatalf("DeleteServerConfig failed: %v", err)
		}
		if len(remaining) != 1 || remaining[0].ID != "b" || remaining[0].APIToken != "secret-beta" {
			t.Fatalf("unexpected remaining servers: %+v", remaining)
		}
		info, err := os.Stat(filepath.Join(dir, ServerConfigFileName))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("server.json perm = %o, want 0600", perm)
		}
	})

	t.Run("removing last server leaves empty servers array", func(t *testing.T) {
		dir := t.TempDir()
		initial := []context.ServerConfig{
			{ID: "only", Name: "Only", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-only"},
		}
		if err := SaveServerConfigs(dir, initial); err != nil {
			t.Fatal(err)
		}
		remaining, err := DeleteServerConfig(dir, "only")
		if err != nil {
			t.Fatalf("DeleteServerConfig failed: %v", err)
		}
		if remaining == nil || len(remaining) != 0 {
			t.Fatalf("expected empty non-nil slice, got %#v", remaining)
		}
		loaded, err := LoadServerConfigs(dir)
		if err != nil || len(loaded) != 0 {
			t.Fatalf("expected 0 loaded servers after deleting last, got %d, err=%v", len(loaded), err)
		}
	})

	t.Run("malformed config returns sanitized error without overwriting", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, ServerConfigFileName)
		original := []byte(`{"api_token":"super-secret-value", broken`)
		if err := os.WriteFile(path, original, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := DeleteServerConfig(dir, "any")
		if err == nil {
			t.Fatal("expected error for malformed server.json")
		}
		if strings.Contains(err.Error(), "super-secret-value") {
			t.Fatalf("error leaked file contents: %v", err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(original) {
			t.Fatal("malformed config overwritten during delete")
		}
	})
}

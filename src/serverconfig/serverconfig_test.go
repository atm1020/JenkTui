package serverconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAssignsStableDefaultIDsAndNames(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	raw := []byte(`{
		"servers": [
			{"jenkins_url": "http://localhost:8080", "username": "alice", "api_token": "tok-1"},
			{"id": "custom", "jenkins_url": "http://localhost:8081", "username": "bob", "api_token": "tok-2"},
			{"jenkins_url": "https://ci.example.com", "username": "carol", "api_token": "tok-3", "ca_cert_path": "/etc/ssl/ca.pem"}
		]
	}`)
	if err := os.WriteFile(filepath.Join(dir, FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if got[0].ID != "jenkins-1" || got[0].Name != "jenkins-1" {
		t.Errorf("got[0] = {ID:%q Name:%q}, want {ID:%q Name:%q}", got[0].ID, got[0].Name, "jenkins-1", "jenkins-1")
	}
	if got[1].ID != "custom" || got[1].Name != "custom" {
		t.Errorf("got[1] = {ID:%q Name:%q}, want {ID:%q Name:%q}", got[1].ID, got[1].Name, "custom", "custom")
	}
	if got[2].ID != "jenkins-3" || got[2].Name != "jenkins-3" || got[2].CACertPath != "/etc/ssl/ca.pem" {
		t.Errorf("got[2] = %+v, want ID/Name jenkins-3 and ca_cert_path", got[2])
	}
}

func TestLoadLegacySingleServerGetsDefaultID(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	raw := []byte(`{"jenkins_url":"http://localhost:8080","username":"admin","api_token":"tok"}`)
	if err := os.WriteFile(filepath.Join(dir, FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != "jenkins-1" || got[0].Name != "jenkins-1" {
		t.Fatalf("got = %+v, want single server with ID/Name jenkins-1", got)
	}
}

func TestLoadRejectsDuplicateIDs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	raw := []byte(`{
		"servers": [
			{"id": "dup", "jenkins_url": "http://localhost:8080", "username": "a", "api_token": "t"},
			{"id": "dup", "jenkins_url": "http://localhost:8081", "username": "b", "api_token": "t"}
		]
	}`)
	if err := os.WriteFile(filepath.Join(dir, FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("Load() err = %v, want duplicate ID error", err)
	}
}

func TestSaveAndDeletePreserveMode0600AndSanitizeErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	servers := []ServerConfig{
		{ID: "alpha", Name: "Alpha", JenkinsURL: "http://localhost:8080", Username: "u1", APIToken: "secret-1"},
		{ID: "beta", Name: "Beta", JenkinsURL: "http://localhost:8081", Username: "u2", APIToken: "secret-2"},
	}
	if err := Save(dir, servers); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	path := filepath.Join(dir, FileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("server.json perm = %o, want 0600", perm)
	}

	remaining, err := Delete(dir, "alpha")
	if err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != "beta" || remaining[0].APIToken != "secret-2" {
		t.Fatalf("remaining = %+v, want [beta]", remaining)
	}
	if _, err := Delete(dir, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete(missing) err = %v, want ErrNotFound", err)
	}
}

func TestDefaultOmitsEmptyCACertPath(t *testing.T) {
	t.Parallel()

	data, err := json.Marshal(Default())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "ca_cert_path") {
		t.Fatalf("marshaled default unexpectedly contains ca_cert_path: %s", data)
	}
}

func TestFindByID(t *testing.T) {
	t.Parallel()

	servers := []ServerConfig{
		{ID: "a", Name: "Alpha"},
		{ID: "b", Name: "Beta"},
	}
	if got := FindByID(servers, "b"); got == nil || got.Name != "Beta" {
		t.Fatalf("FindByID(b) = %+v, want Beta", got)
	}
	if got := FindByID(servers, "missing"); got != nil {
		t.Fatalf("FindByID(missing) = %+v, want nil", got)
	}
}

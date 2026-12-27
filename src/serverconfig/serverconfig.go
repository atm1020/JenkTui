// Package serverconfig owns Jenkins server connection settings (server.json)
// and per-server database identity without depending on TUI or app-context
// packages.
package serverconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// FileName is the filename under the configuration directory that stores
// Jenkins server connections.
const FileName = "server.json"

// ErrNotFound is returned when deleting a server ID that is not configured.
var ErrNotFound = errors.New("server not found")

// ServerConfig holds one Jenkins server connection, loaded from server.json.
type ServerConfig struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	JenkinsURL string `json:"jenkins_url"`
	Username   string `json:"username"`
	APIToken   string `json:"api_token"`
	CACertPath string `json:"ca_cert_path,omitempty"`
}

// ServerDB is the top-level server.json structure.
type ServerDB struct {
	Servers []ServerConfig `json:"servers"`
}

// DefaultID returns the fallback server ID (and per-server database identity)
// assigned to the server at zero-based index when server.json omits an id.
func DefaultID(index int) string {
	return fmt.Sprintf("jenkins-%d", index+1)
}

// Default returns an empty server configuration template.
func Default() *ServerConfig {
	return &ServerConfig{
		ID:         "jenkins",
		Name:       "Jenkins",
		JenkinsURL: "",
		Username:   "",
		APIToken:   "",
		CACertPath: "",
	}
}

// FindByID returns a pointer to the server in servers matching id, or nil.
func FindByID(servers []ServerConfig, id string) *ServerConfig {
	for i := range servers {
		if servers[i].ID == id {
			return &servers[i]
		}
	}
	return nil
}

// Load loads all Jenkins connections from configDir/server.json. The legacy
// single-server object is accepted so existing installations continue to work.
// Empty server IDs receive the deterministic DefaultID for their position so
// every front end shares the same per-server database identity.
func Load(configDir string) ([]ServerConfig, error) {
	configPath := filepath.Join(configDir, FileName)

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return nil, nil
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read server config file %s: %w", configPath, err)
	}

	var db ServerDB
	if err := json.Unmarshal(data, &db); err != nil {
		return nil, fmt.Errorf("failed to parse server config file %s: %w\nPlease check the JSON syntax", configPath, err)
	}
	if db.Servers == nil { // legacy schema or an empty object
		var legacy ServerConfig
		if err := json.Unmarshal(data, &legacy); err != nil {
			return nil, fmt.Errorf("invalid server configuration")
		}
		if legacy.JenkinsURL != "" || legacy.Username != "" || legacy.APIToken != "" {
			db.Servers = []ServerConfig{legacy}
		}
	}
	seen := make(map[string]bool, len(db.Servers))
	for i := range db.Servers {
		cfg := &db.Servers[i]
		if cfg.ID == "" {
			cfg.ID = DefaultID(i)
		}
		if cfg.Name == "" {
			cfg.Name = cfg.ID
		}
		if seen[cfg.ID] {
			return nil, fmt.Errorf("duplicate Jenkins server id %q", cfg.ID)
		}
		seen[cfg.ID] = true
		if err := Validate(cfg); err != nil {
			return nil, fmt.Errorf("invalid server %q in %s: %w", cfg.Name, configPath, err)
		}
	}
	return db.Servers, nil
}

// LoadFirst is retained for callers that only need the first configured server.
func LoadFirst(configDir string) (*ServerConfig, error) {
	servers, err := Load(configDir)
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, fmt.Errorf("no Jenkins servers configured")
	}
	return &servers[0], nil
}

// SaveOne preserves the single-server API while writing the multi-server schema.
func SaveOne(configDir string, cfg *ServerConfig) error {
	return Save(configDir, []ServerConfig{*cfg})
}

// Save writes servers to configDir/server.json atomically with mode 0600.
func Save(configDir string, servers []ServerConfig) error {
	configPath := filepath.Join(configDir, FileName)

	data, err := json.MarshalIndent(ServerDB{Servers: servers}, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal server config: %w", err)
	}

	// Replace atomically: a failed write must not truncate stored credentials.
	file, err := os.CreateTemp(configDir, ".server-*.json")
	if err != nil {
		return fmt.Errorf("failed to create server config file: %w", err)
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("failed to write server config file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("failed to close server config file: %w", err)
	}
	if err := os.Rename(file.Name(), configPath); err != nil {
		return fmt.Errorf("failed to replace server config file: %w", err)
	}
	return nil
}

// Delete removes the server with the given ID from server.json atomically and
// returns the remaining server configurations. Returned errors never include
// credentials or server configuration contents.
func Delete(configDir, id string) ([]ServerConfig, error) {
	if id == "" {
		return nil, ErrNotFound
	}
	servers, err := Load(configDir)
	if err != nil {
		return nil, fmt.Errorf("cannot read server configuration; check %s", FileName)
	}
	remaining := make([]ServerConfig, 0, len(servers))
	found := false
	for _, server := range servers {
		if server.ID == id {
			found = true
			continue
		}
		remaining = append(remaining, server)
	}
	if !found {
		return nil, ErrNotFound
	}
	if err := Save(configDir, remaining); err != nil {
		return nil, fmt.Errorf("cannot save server configuration; check directory permissions and retry")
	}
	return remaining, nil
}

// Validate validates the server configuration fields.
func Validate(cfg *ServerConfig) error {
	if cfg.JenkinsURL == "" {
		return fmt.Errorf("jenkins_url cannot be empty")
	}

	parsedURL, err := url.Parse(cfg.JenkinsURL)
	if err != nil {
		return fmt.Errorf("invalid jenkins_url format")
	}

	if (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Hostname() == "" {
		return fmt.Errorf("jenkins_url must be an absolute http or https URL")
	}
	if parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return fmt.Errorf("jenkins_url must not contain credentials, a query, or a fragment")
	}

	if cfg.Username == "" {
		return fmt.Errorf("username cannot be empty")
	}

	if cfg.APIToken == "" {
		return fmt.Errorf("api_token cannot be empty")
	}

	return nil
}

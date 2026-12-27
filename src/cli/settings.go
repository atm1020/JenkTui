package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/serverconfig"
)

const defaultRequestTimeout = 15 * time.Second

// Settings holds the resolved Jenkins connection, data directory, and default
// request timeout shared with the TUI configuration layout.
type Settings struct {
	Server         serverconfig.ServerConfig
	DataDir        string
	RequestTimeout time.Duration
}

type appPreferences struct {
	LastServerID                 string `json:"last_server_id"`
	JenkinsRequestTimeoutSeconds int    `json:"jenkins_request_timeout_seconds"`
}

func loadAppPreferences(configDir string) (appPreferences, error) {
	path := filepath.Join(configDir, config.ConfigFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return appPreferences{}, nil
		}
		return appPreferences{}, fmt.Errorf("failed to read %s: %w", config.ConfigFileName, err)
	}
	var prefs appPreferences
	if err := json.Unmarshal(data, &prefs); err != nil {
		return appPreferences{}, fmt.Errorf("failed to parse %s: %w", config.ConfigFileName, err)
	}
	return prefs, nil
}

// ResolveSettings loads server configuration from configDir (read-only) and
// selects the target server using serverID, the sole configured server, or
// last_server_id from config.json.
func ResolveSettings(configDir, dataDir, serverID string) (Settings, error) {
	servers, err := serverconfig.Load(configDir)
	if err != nil {
		return Settings{}, err
	}
	if len(servers) == 0 {
		return Settings{}, errors.New("no Jenkins servers configured in server.json")
	}

	prefs, err := loadAppPreferences(configDir)
	if err != nil {
		return Settings{}, err
	}

	timeout := defaultRequestTimeout
	if prefs.JenkinsRequestTimeoutSeconds > 0 {
		timeout = time.Duration(prefs.JenkinsRequestTimeoutSeconds) * time.Second
	}

	selected, err := selectServer(servers, serverID, prefs.LastServerID)
	if err != nil {
		return Settings{}, err
	}

	return Settings{
		Server:         selected,
		DataDir:        dataDir,
		RequestTimeout: timeout,
	}, nil
}

func selectServer(servers []serverconfig.ServerConfig, requestedID, lastServerID string) (serverconfig.ServerConfig, error) {
	if requestedID != "" {
		srv := serverconfig.FindByID(servers, requestedID)
		if srv == nil {
			return serverconfig.ServerConfig{}, fmt.Errorf("server %q not found in server.json", requestedID)
		}
		return *srv, nil
	}
	if len(servers) == 1 {
		return servers[0], nil
	}
	if lastServerID != "" {
		if srv := serverconfig.FindByID(servers, lastServerID); srv != nil {
			return *srv, nil
		}
	}
	return serverconfig.ServerConfig{}, errors.New("multiple Jenkins servers configured; specify --server <id>")
}

func defaultResolveSettings(serverID string) (Settings, error) {
	configDir, err := config.GetConfigDir()
	if err != nil {
		return Settings{}, fmt.Errorf("failed to resolve config directory: %w", err)
	}
	dataDir, err := config.GetDataDir()
	if err != nil {
		return Settings{}, fmt.Errorf("failed to resolve data directory: %w", err)
	}
	return ResolveSettings(configDir, dataDir, serverID)
}

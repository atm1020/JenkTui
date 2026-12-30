package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/serverconfig"
)

const (
	defaultRequestTimeout = 15 * time.Second
	// EnvNoDB overrides config.json's no_db setting when set to a non-empty
	// boolean value accepted by strconv.ParseBool. Overridden by --no-db.
	EnvNoDB = "JENKTUI_NO_DB"
)

// SettingsOptions carries per-invocation CLI flag overrides for settings resolution.
type SettingsOptions struct {
	ServerID string
	NoDB     *bool
}

// Settings holds the resolved Jenkins connection, data directory, default
// request timeout, and database mode shared with the TUI configuration layout.
type Settings struct {
	Server         serverconfig.ServerConfig
	DataDir        string
	RequestTimeout time.Duration
	NoDB           bool
	Actor          core.Actor
}

type appPreferences struct {
	LastServerID                 string `json:"last_server_id"`
	JenkinsRequestTimeoutSeconds int    `json:"jenkins_request_timeout_seconds"`
	NoDB                         bool   `json:"no_db"`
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

// ResolveNoDB determines whether to run without a database.
// Precedence (highest wins):
//  1. CLI flag (--no-db / --no-db=false)
//  2. Environment variable JENKTUI_NO_DB (parsed via strconv.ParseBool)
//  3. Config file setting no_db in config.json
//  4. Default: false (database enabled)
func ResolveNoDB(cfgValue bool, envValue string, flagValue *bool) (bool, error) {
	if flagValue != nil {
		return *flagValue, nil
	}
	if trimmed := strings.TrimSpace(envValue); trimmed != "" {
		parsed, err := strconv.ParseBool(trimmed)
		if err != nil {
			return false, fmt.Errorf("invalid %s=%q (expected boolean such as true/false or 1/0)", EnvNoDB, envValue)
		}
		return parsed, nil
	}
	return cfgValue, nil
}

// ResolveSettings loads server configuration from configDir (read-only) and
// selects the target server using serverID, the sole configured server, or
// last_server_id from config.json.
func ResolveSettings(configDir, dataDir, serverID string) (Settings, error) {
	return resolveSettings(configDir, serverID, nil, func() (string, error) {
		return dataDir, nil
	})
}

func resolveSettings(configDir, serverID string, noDBOverride *bool, resolveDataDir func() (string, error)) (Settings, error) {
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

	noDB, err := ResolveNoDB(prefs.NoDB, os.Getenv(EnvNoDB), noDBOverride)
	if err != nil {
		return Settings{}, err
	}

	var dataDir string
	if !noDB && resolveDataDir != nil {
		dataDir, err = resolveDataDir()
		if err != nil {
			return Settings{}, err
		}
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
		NoDB:           noDB,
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

func defaultResolveSettings(opts SettingsOptions) (Settings, error) {
	configDir, err := config.GetConfigDir()
	if err != nil {
		return Settings{}, fmt.Errorf("failed to resolve config directory: %w", err)
	}
	return resolveSettings(configDir, opts.ServerID, opts.NoDB, func() (string, error) {
		dataDir, err := config.GetDataDir()
		if err != nil {
			return "", fmt.Errorf("failed to resolve data directory: %w", err)
		}
		return dataDir, nil
	})
}

// noDBFlag registers --no-db on fs and returns a function that reports the
// explicit override after fs.Parse: nil when the flag was not given, so the
// environment and config.json still apply. Every subcommand that talks to
// Jenkins registers it, so no-database mode behaves the same everywhere.
func noDBFlag(fs *flag.FlagSet) func() *bool {
	var noDB bool
	fs.BoolVar(&noDB, "no-db", false, "run without opening or writing runs.db (overrides JENKTUI_NO_DB and config.json no_db)")
	return func() *bool {
		var override *bool
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "no-db" {
				v := noDB
				override = &v
			}
		})
		return override
	}
}

func parseTimeoutFlag(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("invalid --timeout %q (expected positive duration like 15s)", raw)
	}
	return parsed, nil
}

func resolveRequestTimeout(configured, override time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	if configured > 0 {
		return configured
	}
	return defaultRequestTimeout
}

// openSession opens a core session that honors settings.NoDB. In no-database
// mode no store is opened or created, and DataDir (empty in that mode) is never
// used, so a command cannot create runs.db by accident.
func openSession(settings Settings) (*core.Session, error) {
	actor := settings.Actor
	if actor == "" {
		actor = core.ActorHuman
	}
	if settings.NoDB {
		return core.OpenWithoutStore(settings.Server, actor)
	}
	return core.Open(settings.Server, settings.DataDir, actor)
}

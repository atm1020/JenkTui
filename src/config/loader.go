package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/serverconfig"
	colortheme "github.com/atm1020/jenktui/src/theme"

	"charm.land/log/v2"
	"dario.cat/mergo"
)

const (
	ConfigFileName       = "config.json"
	ServerConfigFileName = serverconfig.FileName
)

// GetDefaultServerConfig returns an empty server configuration template
func GetDefaultServerConfig() *context.ServerConfig {
	return serverconfig.Default()
}

// GetDefaultConfig returns the default configuration
func GetDefaultConfig() *context.Config {
	return &context.Config{
		PollInterval:                 3,
		PollMaxParallelJobs:          2,
		JenkinsRequestTimeoutSeconds: 15,
		Theme:                        "GitHub Dark",
		LogTimestampMode:             context.LogTimestampCompact,
		Notification: context.NotificationConfig{
			DesktopEnabled: false,
			SoundEnabled:   false,
		},
		KeyMapConfig: getDefaultKeyMapConfig(),
	}
}

// getDefaultKeyMapConfig returns the default keymap configuration
func getDefaultKeyMapConfig() context.KeyMapConfig {
	return context.KeyMapConfig{
		Global: context.GlobalKeyMapConfig{
			Globalsearch:   context.KeyBinding{"ctrl+p"},
			CommandPalette: context.KeyBinding{"P"},
			Back:           context.KeyBinding{"b"},
			Forward:        context.KeyBinding{"]"},
			Quit:           context.KeyBinding{"ctrl+c"},
			HelpToggle:     context.KeyBinding{"?"},
			Help:           context.KeyBinding{"ctrl+g"},
			ThemeSelector:  context.KeyBinding{"ctrl+t"},
			ServerSelector: context.KeyBinding{"ctrl+s"},
			MyRuns:         context.KeyBinding{"m"},
			Favorites:      context.KeyBinding{"f"},
		},
		Dialog: context.DialogKeyMapConfig{
			Error: context.ErrorDialogKeyMapConfig{
				CopyHTML: context.KeyBinding{"y"},
				Close:    context.KeyBinding{"esc"},
			},
			Globalsearch: context.GlobalsearchDialogKeyMapConfig{
				ToggleScope: context.KeyBinding{"S"},
				Help:        context.KeyBinding{"ctrl+g"},
				Quit:        context.KeyBinding{"ctrl+c"},
				ToggleFocus: context.KeyBinding{"tab"},
				FocusUp:     context.KeyBinding{"ctrl+k"},
				FocusDown:   context.KeyBinding{"ctrl+j"},
				Search:      context.KeyBinding{"enter"},
				ClearInput:  context.KeyBinding{"ctrl+r"},
				Down:        context.KeyBinding{"j"},
				Up:          context.KeyBinding{"k"},
				NextPage:    context.KeyBinding{"l"},
				PrevPage:    context.KeyBinding{"h"},
				Select:      context.KeyBinding{"enter"},
				Filter:      context.KeyBinding{"/"},
			},
			CommandPalette: context.CommandPaletteDialogKeyMapConfig{
				Select: context.KeyBinding{"enter"},
				Up:     context.KeyBinding{"up"},
				Down:   context.KeyBinding{"down"},
				Close:  context.KeyBinding{"esc", "ctrl+c"},
			},
			ThemeSelector: context.ThemeSelectorDialogKeyMapConfig{
				Select: context.KeyBinding{"enter"},
				Up:     context.KeyBinding{"up", "k"},
				Down:   context.KeyBinding{"down", "j"},
				Filter: context.KeyBinding{"/"},
				Close:  context.KeyBinding{"ctrl+c"},
			},
			NodeSelector: context.NodeSelectorDialogKeyMapConfig{
				Select: context.KeyBinding{"enter"},
				Up:     context.KeyBinding{"up", "k"},
				Down:   context.KeyBinding{"down", "j"},
				Close:  context.KeyBinding{"ctrl+c"},
			},
			ServerSetup: context.ServerSetupDialogKeyMapConfig{
				Next:     context.KeyBinding{"tab"},
				Previous: context.KeyBinding{"shift+tab"},
				Submit:   context.KeyBinding{"enter"},
				Advanced: context.KeyBinding{"ctrl+a"},
				Close:    context.KeyBinding{"esc", "ctrl+c"},
			},
			ServerSelector: context.ServerSelectorDialogKeyMapConfig{
				Add:    context.KeyBinding{"a"},
				Edit:   context.KeyBinding{"e"},
				Delete: context.KeyBinding{"d"},
				Select: context.KeyBinding{"enter"},
				Up:     context.KeyBinding{"up", "k"},
				Down:   context.KeyBinding{"down", "j"},
				Close:  context.KeyBinding{"ctrl+c"},
			},
			Confirm: context.ConfirmDialogKeyMapConfig{
				LeftRight: context.KeyBinding{"h", "l"},
				Confirm:   context.KeyBinding{"enter", " "},
				Yes:       context.KeyBinding{"y", "Y"},
				No:        context.KeyBinding{"n", "N"},
				Tab:       context.KeyBinding{"tab"},
				Close:     context.KeyBinding{"esc"},
			},
			ParamsView: context.ParamsViewDialogKeyMapConfig{
				Close: context.KeyBinding{"ctrl+c", "esc", "q"},
			},
			BuildParams: context.BuildParamsDialogKeyMapConfig{
				Up:           context.KeyBinding{"up", "shift+tab", "k"},
				Down:         context.KeyBinding{"down", "j"},
				Tab:          context.KeyBinding{"tab"},
				Toggle:       context.KeyBinding{"h", "l"},
				OpenPicker:   context.KeyBinding{"enter"},
				ToggleChoice: context.KeyBinding{"space"},
				Reload:       context.KeyBinding{"ctrl+r"},
				Filter:       context.KeyBinding{"/"},
				NextPage:     context.KeyBinding{"right", "pgdown"},
				PrevPage:     context.KeyBinding{"left", "pgup"},
				GoToStart:    context.KeyBinding{"home"},
				GoToEnd:      context.KeyBinding{"end"},
				Confirm:      context.KeyBinding{"ctrl+s"},
				Close:        context.KeyBinding{"esc", "ctrl+c"},
			},
			ArtifactSelector: context.ArtifactSelectorDialogKeyMapConfig{
				Up:          context.KeyBinding{"up", "k"},
				Down:        context.KeyBinding{"down", "j"},
				Toggle:      context.KeyBinding{"space"},
				Download:    context.KeyBinding{"enter"},
				DownloadAll: context.KeyBinding{"a"},
				Close:       context.KeyBinding{"esc", "ctrl+c"},
			},
		},
		Job: context.JobKeyMapConfig{
			FocusBuilds:        context.KeyBinding{"1"},
			FocusStages:        context.KeyBinding{"2"},
			NextPane:           context.KeyBinding{"tab"},
			PrevPane:           context.KeyBinding{"shift+tab"},
			BackPane:           context.KeyBinding{"esc"},
			Up:                 context.KeyBinding{"up", "k"},
			Down:               context.KeyBinding{"down", "j"},
			BuildsView:         context.KeyBinding{"B"},
			StagesView:         context.KeyBinding{"S"},
			Replay:             context.KeyBinding{"r"},
			Logs:               context.KeyBinding{"L"},
			OpenBuildBrowser:   context.KeyBinding{"o"},
			OpenJobBrowser:     context.KeyBinding{"O"},
			DownloadAttachment: context.KeyBinding{"A"},
			OpenBuildView:      context.KeyBinding{"enter"},
			CancelBuild:        context.KeyBinding{"x"},
			TriggerBuild:       context.KeyBinding{"ctrl+b"},
			Search:             context.KeyBinding{"/"},
			Favorite:           context.KeyBinding{"F"},
			CopyNode:           context.KeyBinding{"n"},
		},
		Folder: context.FolderKeyMapConfig{
			Down:     context.KeyBinding{"down", "j"},
			Up:       context.KeyBinding{"up", "k"},
			Enter:    context.KeyBinding{"enter"},
			Favorite: context.KeyBinding{"F"},
			Search:   context.KeyBinding{"/"},
		},
		Logviewer: context.LogviewerKeyMapConfig{
			Up:              context.KeyBinding{"k", "up"},
			Down:            context.KeyBinding{"j", "down"},
			Right:           context.KeyBinding{"l", "right"},
			Left:            context.KeyBinding{"h", "left"},
			PageUp:          context.KeyBinding{"}"},
			PageDown:        context.KeyBinding{"{"},
			GoToTop:         context.KeyBinding{"gg", "home"},
			GoToBottom:      context.KeyBinding{"G", "end"},
			Search:          context.KeyBinding{"/"},
			Enter:           context.KeyBinding{"enter"},
			ComponentUp:     context.KeyBinding{"ctrl+k"},
			ComponentDown:   context.KeyBinding{"ctrl+j"},
			Next:            context.KeyBinding{"n"},
			Prev:            context.KeyBinding{"p"},
			Wrap:            context.KeyBinding{"w"},
			CycleTimestamps: context.KeyBinding{"t"},
			VisualMode:      context.KeyBinding{"v"},
			Yank:            context.KeyBinding{"y"},
			ExitVisualMode:  context.KeyBinding{"esc"},
		},
		Scriptview: context.ScriptviewKeyMapConfig{
			Run:   context.KeyBinding{"r"},
			Edit:  context.KeyBinding{"e"},
			Up:    context.KeyBinding{"up", "k"},
			Down:  context.KeyBinding{"down", "j"},
			Left:  context.KeyBinding{"left", "h"},
			Right: context.KeyBinding{"right", "l"},
		},
		Build: context.BuildKeyMapConfig{
			FocusStages:          context.KeyBinding{"1"},
			FocusSteps:           context.KeyBinding{"2"},
			FocusLog:             context.KeyBinding{"3"},
			NextPane:             context.KeyBinding{"tab"},
			PrevPane:             context.KeyBinding{"shift+tab"},
			Up:                   context.KeyBinding{"k", "up"},
			Down:                 context.KeyBinding{"j", "down"},
			Select:               context.KeyBinding{"enter"},
			BackPane:             context.KeyBinding{"esc"},
			NextStage:            context.KeyBinding{">"},
			PrevStage:            context.KeyBinding{"<"},
			CycleLogScope:        context.KeyBinding{"s"},
			PrevLogScope:         context.KeyBinding{"S"},
			ZoomLog:              context.KeyBinding{"z"},
			ToggleLogSidebar:     context.KeyBinding{"\\"},
			OpenFullLog:          context.KeyBinding{"L"},
			RetryLog:             context.KeyBinding{"R"},
			FollowLog:            context.KeyBinding{"F"},
			DownloadArtifacts:    context.KeyBinding{"d"},
			DownloadAllArtifacts: context.KeyBinding{"D"},
			CopyNode:             context.KeyBinding{"n"},
			OpenJob:              context.KeyBinding{"ctrl+j"},
			Replay:               context.KeyBinding{"r"},
			ShowParams:           context.KeyBinding{"p"},
			OpenBuildBrowser:     context.KeyBinding{"o"},
			OpenJobBrowser:       context.KeyBinding{"O"},
			TriggerBuild:         context.KeyBinding{"ctrl+b"},
			CancelBuild:          context.KeyBinding{"x"},
		},
		MyRuns: context.MyRunsKeyMapConfig{
			Down:             context.KeyBinding{"down", "j"},
			Up:               context.KeyBinding{"up", "k"},
			Enter:            context.KeyBinding{"enter"},
			OpenJob:          context.KeyBinding{"ctrl+j"},
			Logs:             context.KeyBinding{"L"},
			OpenBuildBrowser: context.KeyBinding{"o"},
			OpenJobBrowser:   context.KeyBinding{"O"},
			Replay:           context.KeyBinding{"r"},
			TriggerBuild:     context.KeyBinding{"ctrl+b"},
			CancelBuild:      context.KeyBinding{"x"},
			Delete:           context.KeyBinding{"d"},
			Filter:           context.KeyBinding{"/"},
			NextField:        context.KeyBinding{"tab"},
			Cancel:           context.KeyBinding{"esc"},
			SortCycle:        context.KeyBinding{"s"},
			Direction:        context.KeyBinding{"S"},
			StatusCycle:      context.KeyBinding{"t"},
			ResetFilter:      context.KeyBinding{"R"},
		},
		Favorites: context.FavoritesKeyMapConfig{
			Down:           context.KeyBinding{"down", "j"},
			Up:             context.KeyBinding{"up", "k"},
			Enter:          context.KeyBinding{"enter"},
			Delete:         context.KeyBinding{"d"},
			JobsTab:        context.KeyBinding{"J"},
			FoldersTab:     context.KeyBinding{"F"},
			MultibranchTab: context.KeyBinding{"M"},
			OpenRuns:       context.KeyBinding{"r"},
			Search:         context.KeyBinding{"/"},
		},
	}
}

// LoadServerConfigs loads all Jenkins connections. The legacy single-server
// object is accepted so existing installations continue to work.
func LoadServerConfigs(configDir string) ([]context.ServerConfig, error) {
	servers, err := serverconfig.Load(configDir)
	if err != nil {
		return nil, err
	}
	if servers != nil {
		log.Info("Server configurations loaded", "count", len(servers))
	}
	return servers, nil
}

// LoadServerConfig is retained for callers that only need the first server.
func LoadServerConfig(configDir string) (*context.ServerConfig, error) {
	return serverconfig.LoadFirst(configDir)
}

func LoadConfig(configDir string) (*context.Config, error) {
	configPath := filepath.Join(configDir, ConfigFileName)

	// Check if config file exists
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		log.Info("Config file not found, creating default config", "path", configPath)

		// Create default config file
		if err := SaveDefaultConfig(configDir); err != nil {
			log.Warn("Failed to create default config file", "error", err)
		}

		return GetDefaultConfig(), nil
	}

	// Read config file
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file %s: %w", configPath, err)
	}

	// Parse JSON
	var cfg context.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config file %s: %w\nPlease check the JSON syntax", configPath, err)
	}

	// Merge with defaults for any missing fields
	defaults := GetDefaultConfig()
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaults.PollInterval
	}

	// Handle missing/empty theme field (backwards compatibility)
	if cfg.Theme == "" {
		cfg.Theme = defaults.Theme
	}

	cfg.LogTimestampMode = normalizeLogTimestampMode(cfg.LogTimestampMode, defaults.LogTimestampMode)

	// Resolve both built-in names and custom <config-dir>/themes/*.json files.
	// Keeping this check in config loading preserves the existing safe fallback
	// while allowing the available set to be data-driven.
	definitions := colortheme.LoadAll(configDir)
	selectedTheme, isValid := colortheme.Find(definitions, cfg.Theme)
	if !isValid {
		log.Warn("Invalid theme in config, using default", "theme", cfg.Theme, "default", defaults.Theme)
		cfg.Theme = defaults.Theme
	} else {
		cfg.Theme = selectedTheme.Name
	}

	// Merge keymap config with defaults
	mergeKeyMapConfig(&cfg.KeyMapConfig, defaults.KeyMapConfig)

	// Validate the config
	if err := ValidateConfig(&cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	log.Info("Config loaded successfully")
	return &cfg, nil
}

// SaveDefaultConfig saves the default configuration to the specified directory
func SaveDefaultConfig(configDir string) error {
	cfg := GetDefaultConfig()
	return SaveConfig(configDir, cfg)
}

// SaveConfig saves the given configuration to the specified directory
func SaveConfig(configDir string, cfg *context.Config) error {
	configPath := filepath.Join(configDir, ConfigFileName)

	// Marshal config to JSON with indentation for readability
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// Write to file
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		return fmt.Errorf("failed to write config file %s: %w", configPath, err)
	}
	if err := os.Chmod(configPath, 0o600); err != nil {
		return fmt.Errorf("failed to secure config file %s: %w", configPath, err)
	}

	log.Info("Config saved successfully", "path", configPath)
	return nil
}

// SaveServerConfig preserves the old API while writing the multi-server schema.
func SaveServerConfig(configDir string, cfg *context.ServerConfig) error {
	return SaveServerConfigs(configDir, []context.ServerConfig{*cfg})
}

func SaveServerConfigs(configDir string, servers []context.ServerConfig) error {
	if err := serverconfig.Save(configDir, servers); err != nil {
		return err
	}
	log.Info("Server config saved successfully", "path", filepath.Join(configDir, ServerConfigFileName))
	return nil
}

// ErrServerNotFound is returned when deleting a server ID that is not configured.
var ErrServerNotFound = serverconfig.ErrNotFound

// DeleteServerConfig removes the server with the given ID from server.json
// atomically and returns the remaining server configurations. Returned errors
// never include credentials or server configuration contents.
func DeleteServerConfig(configDir, id string) ([]context.ServerConfig, error) {
	return serverconfig.Delete(configDir, id)
}

// ValidateServerConfig validates the server configuration fields
func ValidateServerConfig(cfg *context.ServerConfig) error {
	return serverconfig.Validate(cfg)
}

// ValidateConfig validates the configuration fields
func ValidateConfig(cfg *context.Config) error {
	if cfg.PollInterval <= 0 {
		return fmt.Errorf("poll_interval must be greater than 0, got: %d", cfg.PollInterval)
	}

	err := validateTheme(cfg)
	if err != nil {
		return err
	}

	return nil
}

func validateTheme(cfg *context.Config) error {
	// Theme existence depends on the caller's config directory because custom
	// themes are supported. LoadConfig resolves that catalog before reaching
	// this structural validation.
	if strings.TrimSpace(cfg.Theme) == "" {
		return fmt.Errorf("theme cannot be empty")
	}
	return nil
}

func normalizeLogTimestampMode(mode, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case context.LogTimestampCompact:
		return context.LogTimestampCompact
	case context.LogTimestampHide:
		return context.LogTimestampHide
	case context.LogTimestampFull:
		return context.LogTimestampFull
	case "":
		return fallback
	default:
		log.Warn("Invalid log_timestamp_mode in config, using default", "mode", mode, "default", fallback)
		return fallback
	}
}

// mergeKeyMapConfig merges user keymap config with defaults for any missing fields
func mergeKeyMapConfig(cfg *context.KeyMapConfig, defaults context.KeyMapConfig) {
	// Older generated configs used "o" for My Runs' in-app Open Job action.
	// That now collides with the shared Open Build in Browser default. When the
	// new browser binding is absent, migrate that exact old default and let an
	// explicitly configured browser key preserve a deliberate "o" override.
	migrateMyRunsOpenJob := len(cfg.MyRuns.OpenBuildBrowser) == 0 &&
		slices.Equal(cfg.MyRuns.OpenJob, context.KeyBinding{"o"})

	// Older generated configs used "h"/"l" for Build prev/next stage on the
	// former horizontal strip. In the 3-pane vertical timeline, stages use
	// up/down (k/j) and page-wide stage hopping defaults to "<"/">" so "h"/"l"
	// stay free for horizontal scrolling inside the log pane. Migrate that exact
	// old default when the new 3-pane bindings are absent.
	migrateBuildStageNav := len(cfg.Build.FocusStages) == 0 &&
		slices.Equal(cfg.Build.NextStage, context.KeyBinding{"l"}) &&
		slices.Equal(cfg.Build.PrevStage, context.KeyBinding{"h"})

	// Use mergo to merge defaults into cfg for any empty fields
	if err := mergo.Merge(cfg, defaults); err != nil {
		log.Warn("Failed to merge keymap config with defaults", "error", err)
	}
	if migrateMyRunsOpenJob {
		cfg.MyRuns.OpenJob = slices.Clone(defaults.MyRuns.OpenJob)
	}
	if migrateBuildStageNav {
		cfg.Build.NextStage = slices.Clone(defaults.Build.NextStage)
		cfg.Build.PrevStage = slices.Clone(defaults.Build.PrevStage)
	}
}

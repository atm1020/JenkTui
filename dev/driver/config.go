// Package driver manages isolated JenkTui terminal sessions in private tmux
// servers. Both the dev/jt CLI and Go end-to-end tests drive the real terminal
// UI through this package.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultJenkinsURL   = "http://127.0.0.1:8080"
	DefaultJenkinsUser  = "admin"
	DefaultJenkinsToken = "admin"
	DefaultCols         = 160
	DefaultRows         = 45
	DefaultWaitTimeout  = 20 * time.Second
	DefaultReadyTimeout = 30 * time.Second
	DefaultPollInterval = 250 * time.Millisecond

	// DefaultConfigJSON disables desktop and sound notifications so automated
	// verification never pops host alerts.
	DefaultConfigJSON = `{"poll_interval":3,"notification":{"desktop_enabled":false,"sound_enabled":false}}`
)

var (
	// ErrInvalidRunID reports a RUN identifier that does not match [A-Za-z0-9_-]+.
	ErrInvalidRunID = errors.New("invalid RUN id")
	// ErrInvalidConfig reports invalid driver configuration (dimensions, JSON, etc.).
	ErrInvalidConfig = errors.New("invalid driver config")
	// ErrNonLocalURL reports a Jenkins URL that is not on loopback.
	ErrNonLocalURL = errors.New("non-local Jenkins URL")
	// ErrNotRunning reports an operation requiring a running tmux session when none exists.
	ErrNotRunning = errors.New("instance not running")
	// ErrAlreadyRunning reports Up when the RUN already has a live tmux session.
	ErrAlreadyRunning = errors.New("instance already running")
	// ErrInvalidArg reports an invalid argument to a driver operation.
	ErrInvalidArg = errors.New("invalid argument")
	// ErrPaneDead reports that the app process inside the tmux pane has exited.
	ErrPaneDead = errors.New("app process exited")
	// ErrTimeout reports that waiting for a screen or footer match timed out.
	ErrTimeout = errors.New("wait timed out")
	// ErrDoctorFailed reports that one or more doctor health checks failed.
	ErrDoctorFailed = errors.New("doctor found failures")
)

var runPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Config configures isolated session paths, Jenkins target, and terminal geometry.
type Config struct {
	Repo         string
	BinaryPath   string
	JenkinsURL   string
	CACertPath   string
	User         string
	Token        string
	StateRoot    string
	EvidenceRoot string
	Cols         int
	Rows         int
	ConfigJSON   string
	Editor       string
	SecondServer bool
	Development  bool
	ReadyTimeout time.Duration
	PollInterval time.Duration

	// IsolateNotifications strips DISPLAY/WAYLAND_DISPLAY and points
	// DBUS_SESSION_BUS_ADDRESS at a nonexistent per-scenario socket.
	IsolateNotifications bool
}

type redactedConfig Config

func (c Config) redacted() redactedConfig {
	rc := redactedConfig(c)
	if rc.Token != "" {
		rc.Token = "[REDACTED]"
	}
	return rc
}

// String returns a log-safe representation of Config with Token redacted.
func (c Config) String() string {
	return fmt.Sprintf("%+v", c.redacted())
}

// GoString returns a Go-syntax representation of Config with Token redacted.
func (c Config) GoString() string {
	rc := c.redacted()
	return fmt.Sprintf(
		"driver.Config{Repo:%q, BinaryPath:%q, JenkinsURL:%q, CACertPath:%q, User:%q, Token:%q, StateRoot:%q, EvidenceRoot:%q, Cols:%d, Rows:%d, ConfigJSON:%q, Editor:%q, SecondServer:%t, Development:%t, IsolateNotifications:%t, ReadyTimeout:%d, PollInterval:%d}",
		rc.Repo, rc.BinaryPath, rc.JenkinsURL, rc.CACertPath, rc.User, rc.Token,
		rc.StateRoot, rc.EvidenceRoot, rc.Cols, rc.Rows, rc.ConfigJSON, rc.Editor,
		rc.SecondServer, rc.Development, rc.IsolateNotifications, rc.ReadyTimeout, rc.PollInterval,
	)
}

// Format ensures Token is redacted for %v, %+v, %#v, and other fmt verbs.
func (c Config) Format(f fmt.State, verb rune) {
	switch {
	case verb == 'v' && f.Flag('#'):
		fmt.Fprint(f, c.GoString())
	case verb == 'v' && f.Flag('+'):
		fmt.Fprintf(f, "%+v", c.redacted())
	default:
		fmt.Fprintf(f, "%v", c.redacted())
	}
}

// RunInfo describes a RUN directory found under StateRoot.
type RunInfo struct {
	RunID    string
	StateDir string
}

// ValidateRunID checks that runID is safe for paths and private tmux socket names.
func ValidateRunID(runID string) error {
	if !runPattern.MatchString(runID) {
		return fmt.Errorf("%w: RUN id %q must match [A-Za-z0-9_-]+", ErrInvalidRunID, runID)
	}
	return nil
}

// IsLocalURL allows http and https on loopback with an explicit port and no
// userinfo so the plain and TLS dev stacks can be driven while refusing any
// non-disposable Jenkins host or userinfo bypass.
func IsLocalURL(u string) bool {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Opaque != "" || parsed.User != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	host := parsed.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return false
	}
	port := parsed.Port()
	if port == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

// FindRepoRoot returns the git repository root for the current working directory.
func FindRepoRoot(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", errors.New("run jt from inside the jenktui git repository")
	}
	return strings.TrimSpace(string(out)), nil
}

// LoadConfigFromEnv builds and validates Config from the current git repository
// and JT_* environment variables.
func LoadConfigFromEnv(ctx context.Context) (Config, error) {
	repo, err := FindRepoRoot(ctx)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		Repo:         repo,
		BinaryPath:   os.Getenv("JT_BINARY"),
		JenkinsURL:   envOr("JT_JENKINS_URL", DefaultJenkinsURL),
		CACertPath:   os.Getenv("JT_CA_CERT"),
		User:         envOr("JT_JENKINS_USER", DefaultJenkinsUser),
		Token:        envOr("JT_JENKINS_TOKEN", DefaultJenkinsToken),
		StateRoot:    envOr("JT_STATE_ROOT", filepath.Join(os.TempDir(), "jenktui-verify")),
		EvidenceRoot: envOr("JT_EVIDENCE_ROOT", filepath.Join(repo, "dist", "verify")),
		ConfigJSON:   envOr("JT_CONFIG_JSON", DefaultConfigJSON),
		Editor:       os.Getenv("JT_EDITOR"),
		SecondServer: os.Getenv("JT_SECOND_SERVER") == "1",
		Development:  os.Getenv("JT_DEVELOPMENT") != "",
	}
	if cfg.Cols, err = envInt("JT_COLS", DefaultCols); err != nil {
		return Config{}, err
	}
	if cfg.Rows, err = envInt("JT_ROWS", DefaultRows); err != nil {
		return Config{}, err
	}
	return NormalizeConfig(cfg)
}

// NormalizeConfig fills default values for zero fields and validates safety guards
// (localhost Jenkins, readable CA certificate, valid config JSON, terminal size).
func NormalizeConfig(cfg Config) (Config, error) {
	if cfg.JenkinsURL == "" {
		cfg.JenkinsURL = DefaultJenkinsURL
	}
	if cfg.User == "" {
		cfg.User = DefaultJenkinsUser
	}
	if cfg.Token == "" {
		cfg.Token = DefaultJenkinsToken
	}
	if cfg.StateRoot == "" {
		cfg.StateRoot = filepath.Join(os.TempDir(), "jenktui-verify")
	}
	if cfg.EvidenceRoot == "" && cfg.Repo != "" {
		cfg.EvidenceRoot = filepath.Join(cfg.Repo, "dist", "verify")
	}
	if cfg.EvidenceRoot == "" {
		cfg.EvidenceRoot = filepath.Join(cfg.StateRoot, "evidence")
	}
	if cfg.Cols == 0 {
		cfg.Cols = DefaultCols
	}
	if cfg.Rows == 0 {
		cfg.Rows = DefaultRows
	}
	if cfg.ConfigJSON == "" {
		cfg.ConfigJSON = DefaultConfigJSON
	}
	if cfg.ReadyTimeout < 0 {
		return Config{}, fmt.Errorf("%w: ReadyTimeout must not be negative", ErrInvalidConfig)
	}
	if cfg.ReadyTimeout == 0 {
		cfg.ReadyTimeout = DefaultReadyTimeout
	}
	if cfg.PollInterval < 0 {
		return Config{}, fmt.Errorf("%w: PollInterval must not be negative", ErrInvalidConfig)
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = DefaultPollInterval
	}

	if cfg.Cols < 20 {
		return Config{}, fmt.Errorf("%w: JT_COLS=%q must be an integer >= 20", ErrInvalidConfig, strconv.Itoa(cfg.Cols))
	}
	if cfg.Rows < 20 {
		return Config{}, fmt.Errorf("%w: JT_ROWS=%q must be an integer >= 20", ErrInvalidConfig, strconv.Itoa(cfg.Rows))
	}
	if !IsLocalURL(cfg.JenkinsURL) {
		return Config{}, fmt.Errorf("%w: JT_JENKINS_URL=%s is not local; refusing to drive a non-disposable Jenkins", ErrNonLocalURL, cfg.JenkinsURL)
	}
	if cfg.BinaryPath != "" {
		abs, err := validateBinaryPath(cfg.BinaryPath)
		if err != nil {
			return Config{}, err
		}
		cfg.BinaryPath = abs
	}
	if cfg.CACertPath != "" {
		abs, err := filepath.Abs(cfg.CACertPath)
		if err != nil {
			return Config{}, fmt.Errorf("JT_CA_CERT: %w", err)
		}
		cfg.CACertPath = abs
		// The app reads this path itself, so a typo must fail here rather than
		// as an unexplained TLS error inside the instance.
		if _, err := os.Stat(cfg.CACertPath); err != nil {
			return Config{}, fmt.Errorf("JT_CA_CERT=%s is not readable: %w (generate it: go run ./dev/certs)", cfg.CACertPath, err)
		}
	}
	if !json.Valid([]byte(cfg.ConfigJSON)) {
		return Config{}, fmt.Errorf("%w: JT_CONFIG_JSON is not valid JSON", ErrInvalidConfig)
	}
	return cfg, nil
}

// ListRuns lists RUN directories that currently have state under stateRoot.
func ListRuns(stateRoot string) ([]RunInfo, error) {
	entries, err := os.ReadDir(stateRoot)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []RunInfo
	for _, e := range entries {
		if e.IsDir() && runPattern.MatchString(e.Name()) {
			runs = append(runs, RunInfo{
				RunID:    e.Name(),
				StateDir: filepath.Join(stateRoot, e.Name()),
			})
		}
	}
	return runs, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 20 {
		return 0, fmt.Errorf("%w: %s=%q must be an integer >= 20", ErrInvalidConfig, key, v)
	}
	return n, nil
}

// BuildBinary compiles JenkTui from repo into outputPath with CGO_ENABLED=0 and
// returns the absolute path to the resulting executable. Suites can call this
// once and pass the result via Config.BinaryPath to avoid rebuilding per session.
func BuildBinary(ctx context.Context, repo, outputPath string) (string, error) {
	if repo == "" {
		return "", fmt.Errorf("%w: repo path is required to build jenktui", ErrInvalidConfig)
	}
	if outputPath == "" {
		return "", fmt.Errorf("%w: output path is required to build jenktui", ErrInvalidArg)
	}
	absOut, err := filepath.Abs(outputPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(absOut), 0o700); err != nil {
		return "", err
	}
	build := exec.CommandContext(ctx, "go", "build", "-o", absOut, ".")
	build.Dir, build.Env = repo, append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build failed: %w\n%s", err, out)
	}
	return absOut, nil
}

func validateBinaryPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: JT_BINARY=%q: %w", ErrInvalidConfig, path, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("%w: JT_BINARY=%s is not readable: %w", ErrInvalidConfig, abs, err)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%w: JT_BINARY=%s must be a regular executable file", ErrInvalidConfig, abs)
	}
	if st.Mode()&0o111 == 0 {
		return "", fmt.Errorf("%w: JT_BINARY=%s is not executable", ErrInvalidConfig, abs)
	}
	return abs, nil
}

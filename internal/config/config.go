package config

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

const (
	DefaultBindAddr          = "127.0.0.1:8311"
	DefaultWebAuthCookieName = "flapboard_web_token"
)

// Config holds the host daemon configuration (config.yaml).
type Config struct {
	BindAddr          string                   `yaml:"bind_addr"`
	BindAddrs         []string                 `yaml:"bind_addrs,omitempty"`
	ClientURL         string                   `yaml:"client_url,omitempty"`
	StoreDir          string                   `yaml:"store_dir"`
	DBPath            string                   `yaml:"db_path"`
	VantageURL        string                   `yaml:"vantage_url,omitempty"`
	VantageDocPattern string                   `yaml:"vantage_doc_pattern,omitempty"`
	AllowProjects     []string                 `yaml:"allow_projects,omitempty"`
	Tokens            []TokenEntry             `yaml:"tokens,omitempty"`
	Projects          map[string]ProjectConfig `yaml:"projects,omitempty"`
	WebAuth           WebAuthConfig            `yaml:"web_auth,omitempty"`
}

// WebAuthConfig configures optional read authentication for the embedded Web UI.
// Disabled by default for backwards compatibility on loopback setups.
type WebAuthConfig struct {
	Enabled               bool     `yaml:"enabled,omitempty"`
	CookieName            string   `yaml:"cookie_name,omitempty"`
	TrustTailscaleHeader  bool     `yaml:"trust_tailscale_header,omitempty"`
	TailscaleAllowedUsers []string `yaml:"tailscale_allowed_users,omitempty"`
}

// EffectiveCookieName returns the configured login cookie name or DefaultWebAuthCookieName.
func (w WebAuthConfig) EffectiveCookieName() string {
	if name := strings.TrimSpace(w.CookieName); name != "" {
		return name
	}
	return DefaultWebAuthCookieName
}

// TokenEntry defines a named bearer token (inline or referenced from a 0600 file).
type TokenEntry struct {
	Name  string `yaml:"name"`
	File  string `yaml:"file,omitempty"`
	Value string `yaml:"value,omitempty"`
}

// ProjectConfig holds optional per-project overrides such as custom ticket kinds and link targets.
type ProjectConfig struct {
	Kinds         []string `yaml:"kinds,omitempty"`
	VantageURL    string   `yaml:"vantage_url,omitempty"`
	DefaultBranch string   `yaml:"default_branch,omitempty"`
}

// DefaultConfigPath returns ~/.config/flapboard/config.yaml (respecting XDG_CONFIG_HOME).
func DefaultConfigPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "flapboard", "config.yaml"), nil
}

// DefaultDataDir returns ~/.local/share/flapboard (respecting XDG_DATA_HOME).
func DefaultDataDir() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "flapboard"), nil
}

// Init creates config.yaml, store directory, and an initial 0600 bearer token file.
// Returns the config, the generated token string (if newly created), and the token file path.
func Init(configPath, storeDir, dbPath, bindAddr string) (*Config, string, string, error) {
	if configPath == "" {
		var err error
		configPath, err = DefaultConfigPath()
		if err != nil {
			return nil, "", "", err
		}
	}
	cfgDir := filepath.Dir(configPath)
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return nil, "", "", fmt.Errorf("create config dir: %w", err)
	}

	if storeDir == "" || dbPath == "" {
		dataDir, err := DefaultDataDir()
		if err != nil {
			return nil, "", "", err
		}
		if storeDir == "" {
			storeDir = filepath.Join(dataDir, "store")
		}
		if dbPath == "" {
			dbPath = filepath.Join(dataDir, "flapboard.db")
		}
	}
	if bindAddr == "" {
		bindAddr = DefaultBindAddr
	}

	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return nil, "", "", fmt.Errorf("create store dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, "", "", fmt.Errorf("create db dir: %w", err)
	}

	tokenPath := filepath.Join(cfgDir, "token")
	var tokenVal string
	if existing, err := os.ReadFile(tokenPath); err == nil && strings.TrimSpace(string(existing)) != "" {
		tokenVal = strings.TrimSpace(string(existing))
	} else {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, "", "", fmt.Errorf("generate token: %w", err)
		}
		tokenVal = "fb_" + hex.EncodeToString(buf)
		if err := os.WriteFile(tokenPath, []byte(tokenVal+"\n"), 0o600); err != nil {
			return nil, "", "", fmt.Errorf("write token file: %w", err)
		}
	}

	cfg := &Config{
		BindAddr: bindAddr,
		StoreDir: storeDir,
		DBPath:   dbPath,
		Tokens: []TokenEntry{
			{Name: "default", File: filepath.Base(tokenPath)},
		},
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		raw, err := yaml.Marshal(cfg)
		if err != nil {
			return nil, "", "", fmt.Errorf("marshal config: %w", err)
		}
		if err := os.WriteFile(configPath, raw, 0o600); err != nil {
			return nil, "", "", fmt.Errorf("write config: %w", err)
		}
	} else {
		loaded, err := Load(configPath)
		if err != nil {
			return nil, "", "", err
		}
		cfg = loaded
	}

	return cfg, tokenVal, tokenPath, nil
}

// Load reads and resolves a Config from configPath.
func Load(configPath string) (*Config, error) {
	if configPath == "" {
		var err error
		configPath, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", configPath, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", configPath, err)
	}
	cfg.ClientURL = strings.TrimSpace(cfg.ClientURL)
	cfg.WebAuth.CookieName = strings.TrimSpace(cfg.WebAuth.CookieName)
	if len(cfg.WebAuth.TailscaleAllowedUsers) > 0 {
		cleaned := make([]string, 0, len(cfg.WebAuth.TailscaleAllowedUsers))
		for _, u := range cfg.WebAuth.TailscaleAllowedUsers {
			if trimmed := strings.TrimSpace(u); trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		cfg.WebAuth.TailscaleAllowedUsers = cleaned
	}
	if cfg.BindAddr == "" {
		cfg.BindAddr = cfg.EffectiveBindAddrs()[0]
	}
	cfgDir := filepath.Dir(configPath)
	if cfg.StoreDir != "" && !filepath.IsAbs(cfg.StoreDir) {
		cfg.StoreDir = filepath.Join(cfgDir, cfg.StoreDir)
	}
	if cfg.DBPath != "" && !filepath.IsAbs(cfg.DBPath) {
		cfg.DBPath = filepath.Join(cfgDir, cfg.DBPath)
	}
	for i := range cfg.Tokens {
		if cfg.Tokens[i].File != "" && !filepath.IsAbs(cfg.Tokens[i].File) {
			cfg.Tokens[i].File = filepath.Join(cfgDir, cfg.Tokens[i].File)
		}
	}
	return &cfg, nil
}

// EffectiveBindAddrs returns the configured bind addresses in priority order:
// non-empty BindAddrs (trimmed and deduplicated), else BindAddr, else DefaultBindAddr.
func (c *Config) EffectiveBindAddrs() []string {
	if c != nil && len(c.BindAddrs) > 0 {
		seen := make(map[string]struct{}, len(c.BindAddrs))
		out := make([]string, 0, len(c.BindAddrs))
		for _, raw := range c.BindAddrs {
			addr := strings.TrimSpace(raw)
			if addr == "" {
				continue
			}
			if _, ok := seen[addr]; ok {
				continue
			}
			seen[addr] = struct{}{}
			out = append(out, addr)
		}
		if len(out) > 0 {
			return out
		}
	}
	if c != nil {
		if addr := strings.TrimSpace(c.BindAddr); addr != "" {
			return []string{addr}
		}
	}
	return []string{DefaultBindAddr}
}

// AllowedKinds returns the allowed ticket kinds for project (custom override or DefaultKinds).
func (c *Config) AllowedKinds(project string) []string {
	if c != nil && c.Projects != nil {
		if pc, ok := c.Projects[project]; ok && len(pc.Kinds) > 0 {
			return pc.Kinds
		}
	}
	return model.DefaultKinds
}

// ValidateKind checks whether kind is permitted for project.
func (c *Config) ValidateKind(project, kind string) error {
	allowed := c.AllowedKinds(project)
	if !slices.Contains(allowed, kind) {
		return fmt.Errorf("invalid kind %q for project %q (allowed: %s)", kind, project, strings.Join(allowed, ", "))
	}
	return nil
}

// ValidateProject checks slug format and optional allow_projects list.
func (c *Config) ValidateProject(project string) error {
	if err := model.ValidateProjectSlug(project); err != nil {
		return err
	}
	if c != nil && len(c.AllowProjects) > 0 && !slices.Contains(c.AllowProjects, project) {
		return fmt.Errorf("project %q is not in allow_projects", project)
	}
	return nil
}

// ResolveTokens loads all configured bearer token values (from inline values and files).
func (c *Config) ResolveTokens() ([]string, error) {
	var out []string
	for _, entry := range c.Tokens {
		if entry.Value != "" {
			out = append(out, strings.TrimSpace(entry.Value))
		}
		if entry.File != "" {
			b, err := os.ReadFile(entry.File)
			if err != nil {
				return nil, fmt.Errorf("read token %q (%s): %w", entry.Name, entry.File, err)
			}
			v := strings.TrimSpace(string(b))
			if v != "" {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// MatchToken performs constant-time comparison of candidate against validTokens.
func MatchToken(candidate string, validTokens []string) bool {
	if candidate == "" {
		return false
	}
	cb := []byte(candidate)
	for _, vt := range validTokens {
		if subtle.ConstantTimeCompare(cb, []byte(vt)) == 1 {
			return true
		}
	}
	return false
}

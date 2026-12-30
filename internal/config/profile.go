package config

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/prepare"
	"gopkg.in/yaml.v3"
)

type FileConfig struct {
	Providers   map[string]Profile `yaml:"providers"`
	Default     string             `yaml:"default"`
	ExtractMeta bool               `yaml:"extract_meta"`
	LateTraceMB float64            `yaml:"late_trace_mb"`
}

// Profile holds its numbers as floats: into an int, YAML would cut a fraction off without a word.
type Profile struct {
	BaseURL     string         `yaml:"base_url"`
	Model       string         `yaml:"model"`
	Mode        string         `yaml:"mode"`
	Concurrency float64        `yaml:"concurrency"`
	APIKeyEnv   string         `yaml:"api_key_env"`
	Format      string         `yaml:"format"`
	MaxTokens   *float64       `yaml:"max_tokens"`
	ExtraBody   map[string]any `yaml:"extra_body"`
	Timeout     string         `yaml:"timeout"`
}

type ResolvedConfig struct {
	Name        string
	Mode        string
	Format      string
	Model       string
	BaseURL     string
	APIKey      string
	Concurrency int
	Timeout     time.Duration
	MaxTokens   any   // nil when not set
	LateTrace   int64 // the most bytes kept of what a command had written when it ran out of time
}

const (
	defaultConcurrency = 10
	defaultTimeout     = 5 * time.Minute
	defaultLateTraceMB = 16
	maxLateTraceMB     = 1000 // it is held in memory, for each call that ends late
)

func LoadConfig() (*FileConfig, error) {
	path := os.Getenv("CHEAPSHOT_CONFIG")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return &FileConfig{}, nil //nolint:nilerr // no home dir means no config, not an error
		}
		path = filepath.Join(home, ".cheapshot", "config.yaml")
	}

	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		if os.IsNotExist(err) {
			return &FileConfig{}, nil
		}
		return nil, fmt.Errorf("reading config: %w", err)
	}

	var cfg FileConfig
	if err := jsonl.RefuseSecondDocument(data); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if err := rejectUnknownFields(data); err != nil {
		return nil, err
	}
	if err := rejectRawKeys(&cfg); err != nil {
		return nil, err
	}
	if err := validateBaseURLs(&cfg); err != nil {
		return nil, err
	}
	if !(cfg.LateTraceMB >= 0 && cfg.LateTraceMB <= maxLateTraceMB) {
		return nil, fmt.Errorf("config: late_trace_mb %v is not a number from 0 to %d", cfg.LateTraceMB, maxLateTraceMB)
	}
	for name, profile := range cfg.Providers {
		if err := validateValues(&profile); err != nil {
			return nil, fmt.Errorf("provider %q: %w", name, err)
		}
		if isCommand(name) && !reflect.DeepEqual(profile, Profile{Concurrency: profile.Concurrency, Timeout: profile.Timeout}) {
			return nil, fmt.Errorf("provider %q is a command of this machine and takes concurrency and timeout alone", name)
		}
		if profile.Mode == "batch" {
			if err := requireBatchAPI(name); err != nil {
				return nil, err
			}
		}
	}

	warnWorldReadable(path, &cfg)

	return &cfg, nil
}

func ResolveRunConfig(providerFlag, modeFlag string, concurrency int) (*ResolvedConfig, error) {
	if err := validateMode(modeFlag); err != nil {
		return nil, fmt.Errorf("--mode: %w", err)
	}

	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}

	name, err := resolveProviderFromConfig(providerFlag, cfg)
	if err != nil {
		return nil, err
	}

	rc, err := resolveConnection(cfg, name)
	if err != nil {
		return nil, err
	}

	if modeFlag != "" {
		rc.Mode = modeFlag
	}
	if rc.Mode == "" {
		rc.Mode = "batch"
	}
	if rc.Mode != "direct" {
		if err := requireBatchAPI(name); err != nil {
			return nil, err
		}
	}
	if concurrency > 0 {
		rc.Concurrency = concurrency
	}

	return rc, nil
}

// resolveConnection is how to reach the service of one profile: address, key, workers, timeout.
func resolveConnection(cfg *FileConfig, name string) (*ResolvedConfig, error) {
	if err := requireKnown(cfg, name); err != nil {
		return nil, err
	}
	rc := &ResolvedConfig{Name: name}
	applyProfile(rc, cfg, name)
	if keyEnv := cfg.Providers[name].APIKeyEnv; keyEnv != "" && rc.APIKey == "" {
		return nil, fmt.Errorf("provider %q: api_key_env names %s, which is unset or empty", name, keyEnv)
	}
	applyBuiltinDefaults(rc, name)
	if rc.APIKey == "" && (name == "openai" || name == "anthropic") {
		return nil, fmt.Errorf("provider %q has no API key; set %s_API_KEY, or api_key_env in the profile", name, strings.ToUpper(name))
	}
	if rc.BaseURL == "" {
		return nil, fmt.Errorf("provider %q has no base_url", name)
	}
	applyDefaultBounds(rc)
	return rc, nil
}

func applyDefaultBounds(rc *ResolvedConfig) {
	rc.Concurrency = cmp.Or(rc.Concurrency, defaultConcurrency)
	rc.Timeout = cmp.Or(rc.Timeout, defaultTimeout)
}

// isCommand holds for the names of the two commands, as a line-up's call and as a provider alike.
func isCommand(name string) bool { return name == CallClaude || name == CallAgy }

func requireKnown(cfg *FileConfig, name string) error {
	if _, ok := cfg.Providers[name]; ok || name == "openai" || name == "anthropic" {
		return nil
	}
	return fmt.Errorf("unknown provider %q (the configuration holds: %s)", name, names(cfg.Providers))
}

func names[V any](m map[string]V) string {
	return cmp.Or(strings.Join(slices.Sorted(maps.Keys(m)), ", "), "none")
}

func validateValues(p *Profile) error {
	if err := validateMode(p.Mode); err != nil {
		return err
	}
	if p.Format != "" && p.Format != "openai" && p.Format != "anthropic" {
		return fmt.Errorf("unknown format %q (use openai or anthropic)", p.Format)
	}
	if p.Timeout != "" {
		if d, err := time.ParseDuration(p.Timeout); err != nil || d <= 0 {
			return fmt.Errorf("timeout %q is not a duration above zero (use a form like 90s or 30m)", p.Timeout)
		}
	}
	if p.Concurrency < 0 || p.Concurrency != math.Trunc(p.Concurrency) || math.IsInf(p.Concurrency, 0) {
		return fmt.Errorf("concurrency %v is not a whole number from zero up", p.Concurrency)
	}
	if p.MaxTokens != nil {
		if err := prepare.CheckLengthLimit(*p.MaxTokens); err != nil {
			return fmt.Errorf("max_tokens %w", err)
		}
	}
	return nil
}

func validateMode(mode string) error {
	if mode != "" && mode != "batch" && mode != "direct" {
		return fmt.Errorf("unknown mode %q (use batch or direct)", mode)
	}
	return nil
}

func requireBatchAPI(name string) error {
	if name == "openai" || name == "anthropic" {
		return nil
	}
	return fmt.Errorf("provider %q cannot run batches: only the profiles named openai and anthropic can; set mode: direct", name)
}

func resolveProviderFromConfig(flag string, cfg *FileConfig) (string, error) {
	name := flag
	if name == "" {
		name = os.Getenv("CHEAPSHOT_PROVIDER")
	}
	if name == "" {
		name = cfg.Default
	}
	if name == "" {
		return detectProviderName()
	}
	return name, nil
}

func applyProfile(rc *ResolvedConfig, cfg *FileConfig, name string) {
	profile, ok := cfg.Providers[name]
	if !ok {
		return
	}
	rc.Format = profile.Format
	rc.Mode = profile.Mode
	rc.Model = profile.Model
	rc.BaseURL = profile.BaseURL
	rc.Concurrency = int(profile.Concurrency)
	if profile.APIKeyEnv != "" {
		rc.APIKey = os.Getenv(profile.APIKeyEnv)
	}
	if profile.MaxTokens != nil {
		rc.MaxTokens = *profile.MaxTokens
	}
	rc.Timeout, _ = time.ParseDuration(profile.Timeout) // LoadConfig refused a bad value; an unset one is 0
}

func applyBuiltinDefaults(rc *ResolvedConfig, name string) {
	switch name {
	case "openai":
		if rc.Format == "" {
			rc.Format = "openai"
		}
		if rc.APIKey == "" {
			rc.APIKey = os.Getenv("OPENAI_API_KEY")
		}
		if rc.BaseURL == "" {
			rc.BaseURL = envOrDefault("OPENAI_BASE_URL", "https://api.openai.com")
		}
	case "anthropic":
		if rc.Format == "" {
			rc.Format = "anthropic"
		}
		if rc.APIKey == "" {
			rc.APIKey = os.Getenv("ANTHROPIC_API_KEY")
		}
		if rc.BaseURL == "" {
			rc.BaseURL = envOrDefault("ANTHROPIC_BASE_URL", "https://api.anthropic.com")
		}
	default:
		if rc.Format == "" {
			rc.Format = "openai"
		}
	}
}

type PrepareConfig struct {
	Format    string
	Model     string
	MaxTokens any
	ExtraBody map[string]any
}

func ResolvePrepareConfig(providerFlag, modelFlag string) (*PrepareConfig, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}

	name, err := resolveProviderFromConfig(providerFlag, cfg)
	if err != nil {
		return nil, err
	}
	if err := requireKnown(cfg, name); err != nil {
		return nil, err
	}

	pc := &PrepareConfig{Format: "openai"}
	if name == "anthropic" {
		pc.Format = "anthropic"
	}
	if profile, ok := cfg.Providers[name]; ok {
		if profile.Format != "" {
			pc.Format = profile.Format
		}
		if modelFlag == "" {
			pc.Model = profile.Model
		}
		if profile.MaxTokens != nil {
			pc.MaxTokens = *profile.MaxTokens
		}
		pc.ExtraBody = profile.ExtraBody
	}

	if modelFlag != "" {
		pc.Model = modelFlag
	}
	if pc.Model == "" {
		return nil, fmt.Errorf("--model is required (no default in config for %q)", name)
	}

	return pc, nil
}

func detectProviderName() (string, error) {
	hasOpenAI := os.Getenv("OPENAI_API_KEY") != ""
	hasAnthropic := os.Getenv("ANTHROPIC_API_KEY") != ""

	if hasOpenAI && hasAnthropic {
		return "", fmt.Errorf("both OPENAI_API_KEY and ANTHROPIC_API_KEY are set; use -p to pick one")
	}
	if hasOpenAI {
		return "openai", nil
	}
	if hasAnthropic {
		return "anthropic", nil
	}
	return "", fmt.Errorf("no API key found; set OPENAI_API_KEY or ANTHROPIC_API_KEY, or configure a provider in ~/.cheapshot/config.yaml")
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func warnWorldReadable(path string, cfg *FileConfig) {
	hasKey := false
	for _, p := range cfg.Providers {
		if p.APIKeyEnv != "" {
			hasKey = true
			break
		}
	}
	if !hasKey {
		return
	}
	info, err := os.Stat(filepath.Clean(path))
	if err != nil {
		return
	}
	if info.Mode().Perm()&0o044 != 0 {
		fmt.Fprintf(os.Stderr, "warning: %s is readable by others; consider: chmod 600 %s\n", path, path)
	}
}

func rejectUnknownFields(data []byte) error {
	var raw struct {
		Providers map[string]map[string]any `yaml:"providers"`
		Top       map[string]any            `yaml:",inline"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parsing config: %w", err)
	}
	if unknown := unknownFields(raw.Top, FileConfig{}); unknown != "" {
		return fmt.Errorf("config: unknown field: %s", unknown)
	}
	for name, fields := range raw.Providers {
		if unknown := unknownFields(fields, Profile{}); unknown != "" {
			return fmt.Errorf("provider %q: unknown field: %s", name, unknown)
		}
	}
	return nil
}

func unknownFields(fields map[string]any, config any) string {
	t := reflect.TypeOf(config)
	for i := range t.NumField() {
		delete(fields, t.Field(i).Tag.Get("yaml"))
	}
	return strings.Join(slices.Sorted(maps.Keys(fields)), ", ")
}

func rejectRawKeys(cfg *FileConfig) error {
	for name, profile := range cfg.Providers {
		if looksLikeKey(profile.APIKeyEnv) {
			return fmt.Errorf(
				"provider %q: api_key_env looks like a raw API key, not an env var name; "+
					"set api_key_env to the NAME of an environment variable (e.g. MY_API_KEY), not the key itself",
				name,
			)
		}
	}
	return nil
}

func looksLikeKey(s string) bool {
	return strings.HasPrefix(s, "sk-") || strings.HasPrefix(s, "sk-ant-")
}

func validateBaseURLs(cfg *FileConfig) error {
	for name, profile := range cfg.Providers {
		u := strings.TrimRight(profile.BaseURL, "/")
		if strings.HasSuffix(u, "/v1") || strings.Contains(u, "/v1/chat") {
			return fmt.Errorf(
				"provider %q: base_url %q ends with /v1 — cheapshot appends /v1/chat/completions automatically; use the server host only (e.g. http://localhost:8000)",
				name, profile.BaseURL,
			)
		}
	}
	return nil
}

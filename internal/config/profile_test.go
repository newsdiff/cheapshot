package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func useConfig(t *testing.T, yaml string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHEAPSHOT_CONFIG", path)
	t.Setenv("CHEAPSHOT_PROVIDER", "")
	t.Setenv("OPENAI_API_KEY", "test")
	t.Setenv("ANTHROPIC_API_KEY", "test")
}

func wantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("expected an error with %q", parts)
		return
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error should contain %q, got: %v", part, err)
		}
	}
}

func TestLoadConfig_BatchOnlyForBatchProviders(t *testing.T) {
	useConfig(t, "providers: {local: {base_url: 'http://localhost:1', mode: batch}}")
	_, err := LoadConfig()
	wantError(t, err, `"local"`, "openai and anthropic", "mode: direct")

	useConfig(t, "providers: {openai: {mode: batch}, anthropic: {mode: batch}, local: {mode: direct}}")
	if _, err := LoadConfig(); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestResolveRunConfig_BatchOnlyForBatchProviders(t *testing.T) {
	useConfig(t, "providers: {unset: {base_url: 'http://localhost:1'}, local: {base_url: 'http://localhost:1', mode: direct}}")

	_, err := ResolveRunConfig("unset", "", 0)
	wantError(t, err, `"unset"`, "mode: direct")
	_, err = ResolveRunConfig("local", "batch", 0)
	wantError(t, err, `"local"`, "mode: direct")

	for _, args := range [][2]string{{"unset", "direct"}, {"local", ""}, {"openai", ""}, {"anthropic", "batch"}} {
		if _, err := ResolveRunConfig(args[0], args[1], 0); err != nil {
			t.Errorf("%v: unexpected error: %v", args, err)
		}
	}
}

func TestLoadConfig_UnknownFieldFails(t *testing.T) {
	useConfig(t, "defaults: openai")
	_, err := LoadConfig()
	wantError(t, err, "defaults")

	useConfig(t, "providers: {local: {mode: direct, concurency: 4}}")
	_, err = LoadConfig()
	wantError(t, err, `"local"`, "concurency")
}

func TestLoadConfig_KnownFieldsMergeKeysAndExtraBody(t *testing.T) {
	useConfig(t, `
default: big
extract_meta: true
providers:
  small: &base
    base_url: http://localhost:1
    mode: direct
    concurrency: 3
    timeout: 10m
    format: openai
    api_key_env: SOME_KEY
    extra_body: {anything: {goes: 1}}
  big:
    <<: *base
    model: big-model
  empty:
`)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if big := cfg.Providers["big"]; big.Concurrency != 3 || big.Model != "big-model" {
		t.Errorf("merge key lost: %+v", big)
	}

	useConfig(t, "providers: {a: &a {mode: direct, colour: red}, b: {<<: *a}}")
	_, err = LoadConfig()
	wantError(t, err, "colour")
}

func TestLoadConfig_UnknownValueFails(t *testing.T) {
	for field, value := range map[string]string{"mode": "drect", "format": "opnai", "timeout": "30"} {
		useConfig(t, "providers: {local: {"+field+": '"+value+"'}}")
		_, err := LoadConfig()
		wantError(t, err, `"local"`, field, value)
	}
	useConfig(t, "providers: {local: {timeout: '-5m'}}")
	_, err := LoadConfig()
	wantError(t, err, `"local"`, "-5m")
}

func TestLoadConfig_UnusableNumberFails(t *testing.T) {
	for _, tt := range [][3]string{
		{"concurrency", "-3", "-3"},
		{"concurrency", "0.5", "0.5"},
		{"concurrency", ".nan", "NaN"},
		{"concurrency", ".inf", "+Inf"},
		{"max_tokens", "-3", "-3"},
		{"max_tokens", "0", "0"},
		{"max_tokens", "100.5", "100.5"},
		{"max_tokens", ".nan", "NaN"},
		{"max_tokens", ".inf", "+Inf"},
	} {
		useConfig(t, "providers: {local: {"+tt[0]+": "+tt[1]+"}}")
		_, err := LoadConfig()
		wantError(t, err, `"local"`, tt[0]+" "+tt[2]+" is not")
	}

	useConfig(t, "providers: {local: {max_tokens: '100'}}")
	_, err := LoadConfig()
	wantError(t, err, "!!str `100`")
}

func TestResolveRunConfig_UnknownModeFlagFails(t *testing.T) {
	useConfig(t, "")
	_, err := ResolveRunConfig("openai", "drect", 0)
	wantError(t, err, "--mode", "drect")
}

func TestResolveRunConfig_BuiltinNeedsAKey(t *testing.T) {
	useConfig(t, "providers: {openai: {base_url: 'http://localhost:1'}}")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	for name, key := range map[string]string{"openai": "OPENAI_API_KEY", "anthropic": "ANTHROPIC_API_KEY"} {
		for _, mode := range []string{"direct", "batch"} {
			_, err := ResolveRunConfig(name, mode, 0)
			wantError(t, err, `"`+name+`"`, "no API key", key)
		}
	}
}

func TestResolveRunConfig_NamedKeyMustBeSet(t *testing.T) {
	useConfig(t, `providers:
  remote: {base_url: 'http://localhost:1', mode: direct, api_key_env: CHEAPSHOT_TEST_KEY}
  openai: {api_key_env: CHEAPSHOT_TEST_KEY}
  local: {base_url: 'http://localhost:1', mode: direct}`)

	t.Setenv("CHEAPSHOT_TEST_KEY", "")
	for _, name := range []string{"remote", "openai"} {
		_, err := ResolveRunConfig(name, "", 0)
		wantError(t, err, `"`+name+`"`, "CHEAPSHOT_TEST_KEY")
	}
	if rc, err := ResolveRunConfig("local", "", 0); err != nil || rc.APIKey != "" {
		t.Errorf("a profile without api_key_env needs no key, got %+v, %v", rc, err)
	}

	t.Setenv("CHEAPSHOT_TEST_KEY", "k")
	if rc, err := ResolveRunConfig("remote", "", 0); err != nil || rc.APIKey != "k" {
		t.Errorf("the key should come from the named variable, got %+v, %v", rc, err)
	}
}

func TestLoadConfig_ASecondDocumentFails(t *testing.T) {
	useConfig(t, "default: openai\n---\ndefault: anthropic\n")
	_, err := LoadConfig()
	wantError(t, err, "parsing config", "line 2: a second document")
}

package config

import (
	"os"
	"path/filepath"

	"github.com/newsdiff/cheapshot/internal/provider"
	"github.com/newsdiff/cheapshot/internal/provider/anthropic"
	"github.com/newsdiff/cheapshot/internal/provider/openai"
)

// ResolveProvider is the batch client of a profile, for the commands that only handle batches.
func ResolveProvider(providerFlag string) (provider.Provider, error) {
	rc, err := ResolveRunConfig(providerFlag, "batch", 0)
	if err != nil {
		return nil, err
	}
	return rc.BatchProvider(), nil
}

func (rc *ResolvedConfig) BatchProvider() provider.Provider {
	if rc.Name == "anthropic" {
		return anthropic.New(rc.APIKey, rc.BaseURL, rc.Timeout)
	}
	return openai.New(rc.APIKey, rc.BaseURL, rc.Timeout)
}

func DBPath() string {
	if p := os.Getenv("CHEAPSHOT_DB"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".cheapshot", "cheapshot.db")
}

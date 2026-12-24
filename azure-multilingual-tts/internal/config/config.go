// Package config loads add-on options.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
)

type Config struct {
	AzureKey     string `json:"azure_key"`
	AzureRegion  string `json:"azure_region"`
	Language     string `json:"language"`
	Voice        string `json:"voice"`
	Rate         string `json:"rate"`
	DebugLogging bool   `json:"debug_logging"`
}

var (
	regionRE   = regexp.MustCompile(`^[a-z0-9]+$`)
	languageRE = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,4})+$`)
)

// Load reads the Supervisor's options file if present. Environment variables
// override it, so the server can run outside Home Assistant during development.
func Load(path string) (Config, error) {
	cfg := Config{
		Language: "hu-HU",
		Voice:    "en-US-EmmaMultilingualNeural",
		Rate:     "+10%",
	}
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			if err := json.Unmarshal(data, &cfg); err != nil {
				return cfg, fmt.Errorf("parse %s: %w", path, err)
			}
		case !errors.Is(err, os.ErrNotExist):
			return cfg, err
		}
	}

	for env, field := range map[string]*string{
		"AZURE_SPEECH_KEY":      &cfg.AzureKey,
		"AZURE_SPEECH_REGION":   &cfg.AzureRegion,
		"AZURE_SPEECH_LANGUAGE": &cfg.Language,
		"AZURE_SPEECH_VOICE":    &cfg.Voice,
		"AZURE_SPEECH_RATE":     &cfg.Rate,
	} {
		if value, ok := os.LookupEnv(env); ok {
			*field = value
		}
	}

	if cfg.AzureKey == "" {
		return cfg, errors.New("azure_key is not set")
	}
	if !regionRE.MatchString(cfg.AzureRegion) {
		return cfg, fmt.Errorf("azure_region %q is not a region name such as westeurope", cfg.AzureRegion)
	}
	if !languageRE.MatchString(cfg.Language) {
		return cfg, fmt.Errorf("language %q is not a locale such as hu-HU", cfg.Language)
	}
	if cfg.Voice == "" {
		return cfg, errors.New("voice is not set")
	}
	return cfg, nil
}

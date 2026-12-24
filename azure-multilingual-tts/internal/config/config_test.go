package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	for name, tc := range map[string]struct {
		options  string
		env      map[string]string
		language string
		wantErr  bool
	}{
		"defaults to Hungarian": {
			options:  `{"azure_key":"k","azure_region":"westeurope"}`,
			language: "hu-HU",
		},
		"script subtag": {
			options:  `{"azure_key":"k","azure_region":"westeurope","language":"sr-Latn-RS"}`,
			language: "sr-Latn-RS",
		},
		"environment overrides file": {
			options:  `{"azure_key":"k","azure_region":"westeurope","language":"hu-HU"}`,
			env:      map[string]string{"AZURE_SPEECH_LANGUAGE": "sk-SK"},
			language: "sk-SK",
		},
		"bad language": {options: `{"azure_key":"k","azure_region":"westeurope","language":"Hungarian"}`, wantErr: true},
		"missing key":  {options: `{"azure_key":null,"azure_region":"westeurope"}`, wantErr: true},
		"bad region":   {options: `{"azure_key":"k","azure_region":"evil.com/x"}`, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, env := range []string{"AZURE_SPEECH_KEY", "AZURE_SPEECH_REGION", "AZURE_SPEECH_LANGUAGE", "AZURE_SPEECH_VOICE", "AZURE_SPEECH_RATE"} {
				if v, ok := tc.env[env]; ok {
					t.Setenv(env, v)
				} else if _, set := os.LookupEnv(env); set {
					t.Setenv(env, "")
					os.Unsetenv(env)
				}
			}
			path := filepath.Join(t.TempDir(), "options.json")
			if err := os.WriteFile(path, []byte(tc.options), 0o600); err != nil {
				t.Fatal(err)
			}

			cfg, err := Load(path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", cfg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Language != tc.language {
				t.Fatalf("language = %q, want %q", cfg.Language, tc.language)
			}
		})
	}
}

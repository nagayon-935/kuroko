package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
)

// defaultConfig returns the built-in settings. It touches no files.
func defaultConfig(paths Paths) *Config {
	return &Config{
		LogDir: paths.LogDirectory,
		Notifier: NotifierConfig{
			Type: "none",
		},
		Storage: StorageConfig{
			CompressOnClose:     false,
			CompressThresholdMB: 0,
			Rotation: RotationConfig{
				Enabled:        false,
				MaxAgeDays:     30,
				MaxTotalSizeMB: 1024,
			},
		},
		Redaction: RedactionConfig{
			Enabled: false,
		},
		Banner: BannerConfig{
			Enabled: true,
		},
	}
}

// readConfigFile merges config.json into report.Config and records its path
// and unknown-key issues. The legacy location (and legacy log directory) is
// consulted only when the current config file does not exist. It never
// creates anything.
func readConfigFile(report *Report, paths Paths) error {
	cfg := report.Config
	configFile := paths.ConfigFile
	data, err := os.ReadFile(configFile)
	if errors.Is(err, fs.ErrNotExist) {
		// Keep old settings available until an explicit, verified migration.
		configFile = paths.LegacyConfigFile
		data, err = os.ReadFile(configFile)
		if info, statErr := os.Stat(paths.LegacyLogDirectory); statErr == nil && info.IsDir() {
			cfg.LogDir = paths.LegacyLogDirectory
		}
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("reading config %s: %w", configFile, err)
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parsing config %s: %w", configFile, err)
	}
	report.File = configFile
	report.Issues, err = unknownKeys(data)
	if err != nil {
		return fmt.Errorf("parsing config %s: %w", configFile, err)
	}
	return nil
}

// applyEnvironment overlays KUROKO_* environment variables on cfg. String
// variables override only when non-empty; boolean variables override
// whenever they are set (an empty value is a parse error). typeSource names
// where Notifier.Type came from, for validation messages.
func applyEnvironment(cfg *Config) (typeSource string, err error) {
	if v := os.Getenv("KUROKO_LOG_DIR"); v != "" {
		cfg.LogDir = v
	}
	typeSource = "notifier.type"
	if v := os.Getenv("KUROKO_NOTIFIER"); v != "" {
		typeSource = "KUROKO_NOTIFIER"
		cfg.Notifier.Type = v
	}
	if v := os.Getenv("KUROKO_WEBHOOK_URL"); v != "" {
		cfg.Notifier.WebhookURL = v
	}

	for _, override := range []struct {
		name  string
		field *bool
	}{
		{"KUROKO_NOTIFIER_INCLUDE_LOG", &cfg.Notifier.IncludeLog},
		{"KUROKO_NOTIFIER_INCLUDE_ARGS", &cfg.Notifier.IncludeArgs},
	} {
		if v, ok := os.LookupEnv(override.name); ok {
			enabled, err := strconv.ParseBool(v)
			if err != nil {
				return "", fmt.Errorf("parsing %s: %w", override.name, err)
			}
			*override.field = enabled
		}
	}
	return typeSource, nil
}

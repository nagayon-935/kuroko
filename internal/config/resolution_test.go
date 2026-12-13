package config

import (
	"os"
	"path/filepath"
	"testing"
)

func clearKurokoEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"KUROKO_LOG_DIR", "KUROKO_NOTIFIER", "KUROKO_WEBHOOK_URL"} {
		t.Setenv(name, "")
	}
	// LookupEnv semantics: unset (not merely empty) booleans.
	for _, name := range []string{"KUROKO_NOTIFIER_INCLUDE_LOG", "KUROKO_NOTIFIER_INCLUDE_ARGS"} {
		t.Setenv(name, "") // registers restoration of the original value
		os.Unsetenv(name)
	}
}

func TestInspectLegacyLogDirWithoutAnyConfigFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearKurokoEnv(t)
	paths := PathsForHome(home)
	if err := os.MkdirAll(paths.LegacyLogDirectory, 0o700); err != nil {
		t.Fatal(err)
	}

	report, err := Inspect(Options{})

	if err != nil {
		t.Fatal(err)
	}
	if report.LogDir != paths.LegacyLogDirectory {
		t.Errorf("LogDir = %q, want legacy %q", report.LogDir, paths.LegacyLogDirectory)
	}
	if report.File != "" {
		t.Errorf("File = %q, want empty", report.File)
	}
	if _, err := os.Stat(paths.Directory); !os.IsNotExist(err) {
		t.Error("Inspect created the new storage directory")
	}
}

func TestInspectIgnoresLegacyLogDirWhenCurrentConfigExists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearKurokoEnv(t)
	paths := PathsForHome(home)
	if err := os.MkdirAll(paths.LegacyLogDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.Directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.ConfigFile, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	report, err := Inspect(Options{})

	if err != nil || report.LogDir != filepath.Join(paths.Directory, "logs") {
		t.Fatalf("LogDir = %q, err %v; want new default", report.LogDir, err)
	}
}

func TestApplyEnvironmentEmptyBooleanIsParseError(t *testing.T) {
	for _, name := range []string{"KUROKO_NOTIFIER_INCLUDE_LOG", "KUROKO_NOTIFIER_INCLUDE_ARGS"} {
		t.Run(name, func(t *testing.T) {
			clearKurokoEnv(t)
			t.Setenv(name, "")
			cfg := defaultConfig(PathsForHome(t.TempDir()))

			_, err := applyEnvironment(cfg)

			if err == nil {
				t.Fatal("explicitly empty boolean env was silently ignored")
			}
		})
	}
}

func TestApplyEnvironmentUnsetBooleanKeepsFileValue(t *testing.T) {
	clearKurokoEnv(t)
	cfg := defaultConfig(PathsForHome(t.TempDir()))
	cfg.Notifier.IncludeLog = true

	typeSource, err := applyEnvironment(cfg)

	if err != nil || !cfg.Notifier.IncludeLog || typeSource != "notifier.type" {
		t.Fatalf("includeLog=%v typeSource=%q err=%v", cfg.Notifier.IncludeLog, typeSource, err)
	}
}

func TestApplyEnvironmentOverridesAndSource(t *testing.T) {
	clearKurokoEnv(t)
	t.Setenv("KUROKO_NOTIFIER", "slack")
	t.Setenv("KUROKO_NOTIFIER_INCLUDE_ARGS", "true")
	cfg := defaultConfig(PathsForHome(t.TempDir()))

	typeSource, err := applyEnvironment(cfg)

	if err != nil || cfg.Notifier.Type != "slack" || !cfg.Notifier.IncludeArgs || typeSource != "KUROKO_NOTIFIER" {
		t.Fatalf("cfg=%+v typeSource=%q err=%v", cfg.Notifier, typeSource, err)
	}
}

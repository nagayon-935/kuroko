package sshconfig

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestWindowsIncludePaths(t *testing.T) {
	home := t.TempDir()
	absolute := filepath.Join(home, ".ssh", "conf.d", "absolute.conf")
	writeConfig(t, home, "config", "Include conf.d\\relative.conf\nInclude \""+absolute+"\"\nInclude ~\\.ssh\\conf.d\\home.conf\n")
	writeConfig(t, home, "conf.d/absolute.conf", "Host absolute\n")
	writeConfig(t, home, "conf.d/relative.conf", "Host relative\n")
	writeConfig(t, home, "conf.d/home.conf", "Host home\n")
	got, err := Hosts(home)
	if err != nil || !slices.Equal(got, []string{"absolute", "home", "relative"}) {
		t.Fatalf("Hosts = %q, %v", got, err)
	}
}

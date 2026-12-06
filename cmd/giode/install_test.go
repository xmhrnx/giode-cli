package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJDKVersion(t *testing.T) {
	for release, want := range map[string]int{
		`JAVA_VERSION="17.0.9"`:     17,
		`JAVA_VERSION="21"`:         21,
		`JAVA_VERSION="1.8.0_402"`:  8,
		"IMPLEMENTOR=\"Eclipse\"\n": 0,
		`JAVA_VERSION=""`:           0,
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "release"), []byte(release+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := jdkVersion(home); got != want {
			t.Errorf("jdkVersion(%q) = %d, want %d", release, got, want)
		}
	}
	if got := jdkVersion(t.TempDir()); got != 0 {
		t.Errorf("jdkVersion with no release file = %d, want 0", got)
	}
}

func TestCmdInstallTargets(t *testing.T) {
	if err := cmdInstall(nil, true); err == nil {
		t.Error("no target was accepted")
	}
	if err := cmdInstall([]string{"plan9"}, true); err == nil {
		t.Error("an unknown target was accepted")
	}
}

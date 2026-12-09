package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFmtRewritesOnlyGOXFiles(t *testing.T) {
	dir := t.TempDir()
	viewPath := filepath.Join(dir, "view.gox")
	goPath := filepath.Join(dir, "main.go")
	const source = "package p\nvar x=<text>{1+2}</text>\n"
	const goSource = "package p\nvar x=3\n"
	if err := os.WriteFile(viewPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goPath, []byte(goSource), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := cmdFmt([]string{"-check", dir}); err == nil {
		t.Fatal("-check accepted unformatted GOX")
	}
	if got, err := os.ReadFile(viewPath); err != nil || string(got) != source {
		t.Fatalf("-check changed the source: %s, %v", got, err)
	}
	if err := cmdFmt([]string{"-w", dir}); err != nil {
		t.Fatal(err)
	}
	if err := cmdFmt([]string{"-check", dir}); err != nil {
		t.Fatal(err)
	}
	const want = "package p\n\nvar x = <text>{1 + 2}</text>\n"
	if got, err := os.ReadFile(viewPath); err != nil || string(got) != want {
		t.Fatalf("unexpected .gox contents: %s, %v", got, err)
	}
	if got, err := os.ReadFile(goPath); err != nil || string(got) != goSource {
		t.Fatalf("changed a plain Go file: %s, %v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("formatting created another file: %v, %v", entries, err)
	}
}

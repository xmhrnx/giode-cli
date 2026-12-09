package gox

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var (
	knownOS   = set("aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos")
	knownArch = set("386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm")
)

func set(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// OutputName returns the Go file generated from the .gox file path:
// view.gox gives view_gox.go. _test and _GOOS/_GOARCH suffixes stay
// last, so they keep their meaning: view_windows.gox gives
// view_gox_windows.go, view_test.gox view_gox_test.go.
func OutputName(path string) string {
	dir, base := filepath.Split(path)
	base = strings.TrimSuffix(base, Ext)
	parts := strings.Split(base, "_")
	// As go/build reads them: the first part is never a suffix.
	n := len(parts)
	keep := n
	if keep > 1 && parts[keep-1] == "test" {
		keep--
	}
	if keep > 1 && knownArch[parts[keep-1]] {
		keep--
		if keep > 1 && knownOS[parts[keep-1]] {
			keep--
		}
	} else if keep > 1 && knownOS[parts[keep-1]] {
		keep--
	}
	out := append(append(append([]string{}, parts[:keep]...), "gox"), parts[keep:]...)
	return filepath.Join(dir, strings.Join(out, "_")+".go")
}

// Overlay translates views in root into a private build directory. Go sees the
// replacements under their logical names, retaining package and platform rules.
func Overlay(root, work string, schema *Schema) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	replace := make(map[string]string)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") && strings.Contains(d.Name(), "_gox") {
			// Ignore obsolete sidecars from earlier CLI versions without deleting them.
			if name, ok := generatedFrom(path); ok {
				if _, err := os.Stat(filepath.Join(filepath.Dir(path), name)); errors.Is(err, fs.ErrNotExist) {
					replace[path] = ""
				}
			}
			return nil
		}
		if filepath.Ext(path) != Ext {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, problems, err := check(path, src, schema, true, path)
		if err == nil {
			err = errors.Join(problems...)
		}
		if err != nil {
			return err
		}
		virtual := OutputName(path)
		// Pick another virtual basename if the conventional name is real Go
		// source. Prefixing preserves the original GOOS/GOARCH and test suffixes.
		for {
			_, statErr := os.Lstat(virtual)
			_, reserved := replace[virtual]
			if !reserved && errors.Is(statErr, fs.ErrNotExist) {
				break
			}
			if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
				return statErr
			}
			if name, ok := generatedFrom(virtual); ok && name == d.Name() {
				break
			}
			virtual = filepath.Join(filepath.Dir(virtual), "giode_"+filepath.Base(virtual))
		}
		backing := filepath.Join(work, fmt.Sprintf("view-%d.go", len(replace)))
		if err := os.WriteFile(backing, out, 0600); err != nil {
			return err
		}
		replace[virtual] = backing
		return nil
	})
	if err != nil || len(replace) == 0 {
		return "", err
	}
	data, err := json.Marshal(struct{ Replace map[string]string }{replace})
	if err != nil {
		return "", err
	}
	manifest := filepath.Join(work, "overlay.json")
	return manifest, os.WriteFile(manifest, data, 0600)
}

// GeneratedFrom returns the name of the .gox file next to it that the Go
// file at path was generated from, by its first line.
func GeneratedFrom(path string) (string, bool) { return generatedFrom(path) }

// generatedFrom returns the .gox file a Go file was generated from, by
// its first line.
func generatedFrom(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	// gofmt places build constraints before the generated header.
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "//go:build ") || strings.HasPrefix(line, "// +build ") {
			continue
		}
		name, ok := strings.CutPrefix(line, headerPrefix)
		if !ok {
			return "", false
		}
		name, ok = strings.CutSuffix(name, ". DO NOT EDIT.")
		if !ok || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) || !strings.HasSuffix(name, Ext) {
			return "", false
		}
		return name, true
	}
	return "", false
}

// skipDir reports whether to skip a directory when looking for views.
func skipDir(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "vendor" || name == "testdata" || name == "node_modules"
}

// HasFiles reports whether there's a .gox file under root.
func HasFiles(root string) bool {
	found := errors.New("found")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), Ext) {
			return found
		}
		return nil
	})
	return err == found
}

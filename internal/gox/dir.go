package gox

import (
	"bytes"
	"errors"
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

// Result is what GenerateDir did.
type Result struct {
	// Written are the Go files written or rewritten; Removed those
	// removed because their .gox file is gone. Files already up to date
	// are in neither.
	Written, Removed []string
	// Files counts the .gox files found.
	Files int
}

// GenerateDir generates the Go of every .gox file under root, with the
// schema of Giode's styles (nil for the built-in one), skipping
// hidden directories, vendor, testdata and node_modules. A Go file is
// rewritten only when it changes, and one generated from a .gox file
// that's gone is removed. The errors of all files are joined.
func GenerateDir(root string, schema *Schema) (Result, error) {
	var res Result
	var errs []error
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && skipDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case strings.HasSuffix(name, Ext):
			res.Files++
			wrote, err := generateFile(path, schema)
			if err != nil {
				errs = append(errs, err)
			} else if wrote {
				res.Written = append(res.Written, OutputName(path))
			}
		case strings.HasSuffix(name, ".go"):
			if src, ok := generatedFrom(path); ok {
				if _, err := os.Stat(filepath.Join(filepath.Dir(path), src)); errors.Is(err, fs.ErrNotExist) {
					if err := os.Remove(path); err != nil {
						errs = append(errs, err)
					} else {
						res.Removed = append(res.Removed, path)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	return res, errors.Join(errs...)
}

// generateFile writes the Go of one .gox file, reporting whether it
// changed.
func generateFile(path string, schema *Schema) (bool, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	out, err := Generate(path, src, schema)
	if err != nil {
		return false, err
	}
	return Write(path, out)
}

// Write writes out, the Go generated from the .gox file at path, next to
// it, reporting whether the file changed. It won't overwrite a Go file
// that wasn't generated.
func Write(path string, out []byte) (bool, error) {
	dst := OutputName(path)
	if old, err := os.ReadFile(dst); err == nil {
		if bytes.Equal(old, out) {
			return false, nil
		}
		if _, ok := generatedFrom(dst); !ok {
			return false, errors.New(dst + " exists and wasn't generated from " + filepath.Base(path) + ": rename one of them")
		}
	}
	return true, os.WriteFile(dst, out, 0o644)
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
	buf := make([]byte, 256)
	n, _ := f.Read(buf)
	line, _, _ := bytes.Cut(buf[:n], []byte("\n"))
	rest, ok := bytes.CutPrefix(line, []byte(headerPrefix))
	if !ok {
		return "", false
	}
	name, ok := bytes.CutSuffix(rest, []byte(". DO NOT EDIT."))
	if !ok || !bytes.HasSuffix(name, []byte(Ext)) || bytes.ContainsAny(name, `/\`) {
		return "", false
	}
	return string(name), true
}

// skipDir reports whether GenerateDir leaves a directory out.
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

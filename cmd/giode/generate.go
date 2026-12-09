package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/xmhrnx/giode-cli/internal/config"
	"github.com/xmhrnx/giode-cli/internal/gox"
)

const generateUsage = `
giode generate [file.gox | dir]

Print the translated Go for one file, or check all views in a directory
(default: the current module). Build, run and release compile views directly.
`

func cmdGenerate(args []string) error {
	fs := flags("generate", generateUsage)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	dir := moduleRoot(".")
	if len(pos) > 1 {
		return fmt.Errorf("expected one file or directory")
	}
	if len(pos) == 1 {
		dir = pos[0]
		if filepath.Ext(dir) == gox.Ext {
			src, err := os.ReadFile(dir)
			if err != nil {
				return err
			}
			out, err := gox.Generate(dir, src, gox.LoadSchema(filepath.Dir(dir)))
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(out)
			return err
		}
	}
	work, err := os.MkdirTemp("", "giode-gox-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	_, err = gox.Overlay(dir, work, schemaFor(dir))
	return err
}

// prepareViews makes one overlay available to Go subprocesses for this command.
func prepareViews(c *config.Config) (func(), error) {
	root := moduleRoot(c.Dir)
	work, err := os.MkdirTemp("", "giode-gox-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { os.RemoveAll(work) }
	overlay, err := gox.Overlay(root, work, schemaFor(root))
	if err != nil {
		cleanup()
		return nil, err
	}
	if overlay == "" {
		cleanup()
		return func() {}, nil
	}
	old, set := os.LookupEnv("GOFLAGS")
	cmd := exec.Command("go", "env", "GOFLAGS")
	cmd.Dir = root
	effective, err := cmd.Output()
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("read GOFLAGS: %w", err)
	}
	flags := strings.TrimSpace(string(effective))
	if err := mergeGoOverlay(c.Dir, flags, overlay); err != nil {
		cleanup()
		return nil, err
	}
	flag := "-overlay=" + overlay
	if strings.ContainsAny(flag, " \t") {
		quote := "'"
		if strings.Contains(flag, quote) {
			quote = "\""
		}
		if strings.Contains(flag, quote) {
			cleanup()
			return nil, fmt.Errorf("cannot quote overlay path %q", overlay)
		}
		flag = quote + flag + quote
	}
	if err = os.Setenv("GOFLAGS", strings.TrimSpace(flags+" "+flag)); err != nil {
		cleanup()
		return nil, err
	}
	return func() {
		if set {
			os.Setenv("GOFLAGS", old)
		} else {
			os.Unsetenv("GOFLAGS")
		}
		cleanup()
	}, nil
}

// GOFLAGS uses whitespace-separated flags with optional quotes around an entire
// flag. Go honors only the last -overlay, so carry its other entries forward.
var goFlagField = regexp.MustCompile(`'[^']*'|"[^"]*"|[^[:space:]]+`)

func mergeGoOverlay(dir, flags, manifest string) error {
	if !strings.Contains(flags, "-overlay=") {
		return nil
	}
	var previous string
	for _, word := range goFlagField.FindAllString(flags, -1) {
		if len(word) >= 2 && (word[0] == '\'' || word[0] == '"') && word[len(word)-1] == word[0] {
			word = word[1 : len(word)-1]
		}
		if path, ok := strings.CutPrefix(strings.TrimPrefix(word, "-"), "overlay="); ok {
			previous = path
		}
	}
	if previous == "" {
		return nil
	}
	abs := func(path string) string {
		if path == "" || filepath.IsAbs(path) {
			return filepath.Clean(path)
		}
		return filepath.Join(dir, path)
	}
	type overlay struct{ Replace map[string]string }
	read := func(path string) (overlay, error) {
		var o overlay
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &o)
		}
		return o, err
	}
	old, err := read(abs(previous))
	if err != nil {
		return fmt.Errorf("read existing Go overlay: %w", err)
	}
	current, err := read(manifest)
	if err != nil {
		return err
	}
	for from, to := range old.Replace {
		if from == "" {
			return fmt.Errorf("empty filename in existing Go overlay")
		}
		from = abs(from)
		if _, translated := current.Replace[from]; !translated {
			if to != "" {
				to = abs(to)
			}
			current.Replace[from] = to
		}
	}
	data, err := json.Marshal(current)
	if err != nil {
		return err
	}
	return os.WriteFile(manifest, data, 0600)
}

func schemaFor(dir string) *gox.Schema {
	if !gox.HasFiles(dir) {
		return nil
	}
	return gox.LoadSchema(dir)
}

// moduleRoot returns the directory of the go.mod at or above dir, or dir
// when there's none.
func moduleRoot(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	for d := abs; ; {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		d = parent
	}
}

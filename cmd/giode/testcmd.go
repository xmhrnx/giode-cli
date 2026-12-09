package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/xmhrnx/giode-cli/internal/config"
)

const testUsage = "giode test [-C directory] [go test flags and packages]"

// cmdTest passes test flags and package patterns unchanged to Go.
func cmdTest(args []string) error {
	dir := "."
	if len(args) > 0 {
		switch {
		case args[0] == "-C":
			if len(args) < 2 {
				return errors.New("-C needs a directory")
			}
			dir, args = args[1], args[2:]
		case strings.HasPrefix(args[0], "-C="):
			dir, args = strings.TrimPrefix(args[0], "-C="), args[1:]
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return errors.New("test directory does not exist: " + dir)
	}
	c := &config.Config{Dir: dir}
	cleanup, err := prepareViews(c)
	if err != nil {
		return err
	}
	defer cleanup()
	return run(command(c, "go", append([]string{"test"}, args...)...))
}

package main

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/xmhrnx/giode-cli/internal/config"
)

const devUsage = `giode dev [-C directory] [-- app arguments]

Watch a desktop project and open its inspector and profiler in a second window.
After a build error the running app stays open until the next successful build.`

func cmdDev(args []string) error {
	fs := flags("dev", devUsage)
	dir := fs.String("C", ".", "project directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return watchDesktop(*dir, fs.Args(), true, false)
}

type fileStamp struct {
	size     int64
	modified time.Time
}

func projectFiles(root string) (map[string]fileStamp, error) {
	files := make(map[string]fileStamp)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "dist" || d.Name() == "node_modules" || d.Name() == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasSuffix(path, "~") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files[path] = fileStamp{info.Size(), info.ModTime()}
		return nil
	})
	return files, err
}

func buildWatched(ctx context.Context, c *config.Config, bin string) error {
	clean, err := prepareViews(c)
	if err != nil {
		return err
	}
	defer clean()
	gb, err := prepareGio(c, "desktop")
	if err != nil {
		return err
	}
	defer gb.cleanup()
	args := []string{"build", "-o", bin, "-ldflags", desktopLdflags(c, hostTarget())}
	args = append(args, gb.goArgs()...)
	args = append(args, pkgPath(c))
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = c.Dir
	cmd.Stderr = os.Stderr
	cmd.Stdout = os.Stdout
	return run(cmd)
}

func watchDesktop(dir string, args []string, inspect, mcp bool) error {
	c, err := loadProject(dir)
	if err != nil {
		return err
	}
	root := moduleRoot(c.Dir)
	tmp, err := os.MkdirTemp("", "giode-dev-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	var child *exec.Cmd
	var done chan error
	stop := func() {
		if child != nil {
			child.Process.Kill()
			<-done
			child = nil
			done = nil
		}
	}
	defer stop()
	var previous map[string]fileStamp
	var slot int
	for {
		current, err := projectFiles(root)
		if err != nil {
			return err
		}
		if previous == nil || !maps.Equal(current, previous) {
			previous = current
			fmt.Println("Building…")
			c, err = loadProject(dir)
			var bin string
			if err == nil {
				slotDir := filepath.Join(tmp, fmt.Sprint(slot))
				if err := os.MkdirAll(slotDir, 0o700); err != nil {
					return err
				}
				bin = filepath.Join(slotDir, binaryName(c))
				if runtime.GOOS == "windows" {
					bin += ".exe"
				}
				err = buildWatched(ctx, c, bin)
			}
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				fmt.Println("Waiting for changes…")
			} else {
				stop()
				cmd := command(c, bin, args...)
				cmd.Env = os.Environ()
				if inspect {
					cmd.Env = append(cmd.Env, "GIODE_DEVTOOLS=1")
				}
				if mcp {
					cmd.Env = append(cmd.Env, "GIODE_MCP=1")
				}
				if err := cmd.Start(); err != nil {
					return err
				}
				slot = 1 - slot
				child = cmd
				done = make(chan error, 1)
				go func(ch chan<- error) { ch <- cmd.Wait() }(done)
				fmt.Printf("Running %s. Watching %s\n", c.App.Name, root)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-done:
			child = nil
			return err
		case <-tick.C:
		}
	}
}

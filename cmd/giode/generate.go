package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/xmhrnx/giode-cli/internal/config"
	"github.com/xmhrnx/giode-cli/internal/gox"
)

const generateUsage = `
giode generate [dir]

Turns the .gox files under dir (default: the current module) into Go:
view.gox gives view_gox.go next to it. A .gox file is Go whose
expressions may be elements:

	return <stack style={{Gap: 16}}>
		<text style={{FontSize: 48}}>{count.Get()}</text>
		{add}
	</stack>

giode build, run and release generate before building, so this is for
other tools: go build, go test, gopls. Commit the generated files so the
module builds with plain go build. A Go file whose .gox file is gone is
removed; a file that's up to date isn't rewritten.
`

func cmdGenerate(args []string) error {
	fs := flags("generate", generateUsage)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	dir := "."
	switch len(pos) {
	case 0:
		dir = moduleRoot(dir)
	case 1:
		dir = pos[0]
	default:
		return fmt.Errorf("one directory at most")
	}
	res, err := gox.GenerateDir(dir, schemaFor(dir))
	report(res)
	if err == nil && res.Files == 0 {
		fmt.Println("No .gox files under " + dir + ".")
	}
	return err
}

// generateViews generates the Go of the project module's .gox files
// before a build; a project without any is left as it is.
func generateViews(c *config.Config) error {
	root := moduleRoot(c.Dir)
	res, err := gox.GenerateDir(root, schemaFor(root))
	report(res)
	return err
}

// schemaFor returns the style schema of the Giode the module in dir
// uses, looking it up only when there are .gox files.
func schemaFor(dir string) *gox.Schema {
	if !gox.HasFiles(dir) {
		return nil
	}
	return gox.LoadSchema(dir)
}

// report prints the files generate wrote and removed.
func report(res gox.Result) {
	for _, p := range res.Written {
		fmt.Println("generated " + rel(p))
	}
	for _, p := range res.Removed {
		fmt.Println("removed " + rel(p) + " (its .gox file is gone)")
	}
}

func rel(p string) string {
	if wd, err := os.Getwd(); err == nil {
		if r, err := filepath.Rel(wd, p); err == nil {
			return r
		}
	}
	return p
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

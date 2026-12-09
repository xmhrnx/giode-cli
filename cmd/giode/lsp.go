package main

import (
	"os"

	"github.com/xmhrnx/giode-cli/internal/lsp"
)

const lspUsage = `
giode lsp [--gopls path] [--no-generate-on-save]

Runs the language server for .gox files on standard input and output,
for editor extensions. It completes and explains tags, attributes and
style={{...}} values from the style schema of the project's Giode
version, reports what giode generate would, and passes the Go in .gox
files to gopls (found on PATH; --gopls off runs none) through the
generated code, for Go completion, hover, go to definition and errors.

Saving a .gox file without mistakes writes its _gox.go file, unless
--no-generate-on-save is given. Editors can set the same options in the
initialize request: {"gopls": "...", "generateOnSave": false}.
`

func cmdLSP(args []string) error {
	fs := flags("lsp", lspUsage)
	gopls := fs.String("gopls", "", "the gopls to run (\"off\" for none)")
	noGen := fs.Bool("no-generate-on-save", false, "don't write _gox.go files on save")
	fs.Bool("stdio", true, "talk on standard input and output (the only way)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	opts := lsp.Options{Gopls: *gopls}
	if *noGen {
		f := false
		opts.GenerateOnSave = &f
	}
	return lsp.Serve(os.Stdin, os.Stdout, opts)
}

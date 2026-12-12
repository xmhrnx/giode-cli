package main

import (
	"os"

	"github.com/xmhrnx/giode-cli/internal/lsp"
)

const lspUsage = `
giode lsp [--gopls path] [--log file]

Runs the language server for .gox files on standard input and output,
for editor extensions. It completes and explains tags, attributes and
style={{...}} values from the style schema of the project's Giode
version. It reports GOX syntax and style errors as you type. For Go
completion, hover, definitions and type errors, it sends an in-memory
translation to gopls. It finds gopls on PATH by default. Use --gopls off
to disable Go features.

--log appends every message between the editor, the server and gopls to
a file, to see what goes wrong.
`

func cmdLSP(args []string) error {
	fs := flags("lsp", lspUsage)
	gopls := fs.String("gopls", "", "the gopls to run (\"off\" for none)")
	fs.Bool("no-generate-on-save", false, "accepted for compatibility; views are always kept in memory")
	logFile := fs.String("log", "", "append every message to this file")
	fs.Bool("stdio", true, "talk on standard input and output (the only way)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	opts := lsp.Options{Gopls: *gopls}
	if *logFile != "" {
		f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		opts.Log = f
	}
	return lsp.Serve(os.Stdin, os.Stdout, opts)
}

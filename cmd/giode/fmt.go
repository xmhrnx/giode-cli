package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/xmhrnx/giode-cli/internal/gox"
)

const fmtUsage = `
Usage: giode fmt [-w | -check] [file.gox | directory ...]

Format GOX source. Directories are searched recursively. With no paths,
read standard input. By default write the formatted source to standard
output. -w rewrites files in place, and -check lists unformatted files
and exits unsuccessfully if any need formatting.
`

func cmdFmt(args []string) error {
	flags := flags("fmt", fmtUsage)
	write := flags.Bool("w", false, "rewrite the input files")
	check := flags.Bool("check", false, "list files that need formatting and exit unsuccessfully")
	paths, err := parse(flags, args)
	if err != nil {
		return err
	}
	if *write && *check {
		return errors.New("use either -w or -check")
	}
	if len(paths) == 0 {
		if *write || *check {
			return errors.New("-w and -check require a file or directory")
		}
		src, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		out, err := gox.Format("stdin", src)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(out)
		return err
	}

	unformatted := false
	formatFile := func(path string, mode fs.FileMode) error {
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, err := gox.Format(path, src)
		if err != nil {
			return err
		}
		changed := !bytes.Equal(src, out)
		switch {
		case *check && changed:
			unformatted = true
			fmt.Println(path)
		case *write && changed:
			return replaceFormatted(path, out, mode)
		case !*check && !*write:
			_, err = os.Stdout.Write(out)
		}
		return err
	}
	for _, path := range paths {
		if err := walkFormatFiles(path, formatFile); err != nil {
			return err
		}
	}
	if unformatted {
		return errors.New("GOX files need formatting")
	}
	return nil
}

func walkFormatFiles(path string, visit func(string, fs.FileMode) error) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() || filepath.Ext(path) != gox.Ext {
			return fmt.Errorf("%s is not a .gox file", path)
		}
		return visit(path, info.Mode())
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(current string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && current != root {
			if strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" {
				return filepath.SkipDir
			}
		}
		if !d.Type().IsRegular() || filepath.Ext(name) != gox.Ext {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return visit(current, info.Mode())
	})
}

func replaceFormatted(path string, out []byte, mode fs.FileMode) error {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".giode-fmt-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(out)
	modeErr := temp.Chmod(mode.Perm())
	closeErr := temp.Close()
	if err := errors.Join(writeErr, modeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

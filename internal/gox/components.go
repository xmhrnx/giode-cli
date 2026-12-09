package gox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

// Keep Go identifiers intact. Only identifiers used as tags are looked up
// without case, after parsing the translated file so imports and declarations
// following JSX are visible.

type identifiers map[string]bool

func (ids identifiers) lookup(tag string) (string, error) {
	if ids[tag] {
		return tag, nil
	}
	found := ""
	for name := range ids {
		if strings.EqualFold(name, tag) {
			if found != "" {
				return "", fmt.Errorf("ambiguous component <%s>: use the Go spelling", tag)
			}
			found = name
		}
	}
	if found == "" {
		// Leave undefined names for the Go compiler to diagnose.
		return tag, nil
	}
	return found, nil
}

func (ids identifiers) addFile(f *ast.File) {
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				ids[d.Name.Name] = true
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					for _, n := range s.Names {
						ids[n.Name] = true
					}
				case *ast.TypeSpec:
					ids[s.Name.Name] = true
				}
			}
		}
	}
}

func packageIdentifiers(dir, pkg, skip string, schema *Schema) identifiers {
	ids := identifiers{}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || name == skip || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		path := filepath.Join(dir, name)
		var src any
		switch filepath.Ext(name) {
		case ".go":
		case Ext:
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			out, _, err := check(path, raw, schema, false, name)
			if err != nil {
				continue
			}
			src = out
		default:
			continue
		}
		f, _ := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if f != nil && f.Name != nil && f.Name.Name == pkg {
			ids.addFile(f)
		}
	}
	return ids
}

// A package containing only .gox files is invisible to go list until the
// overlay exists. Locate its sources relative to the module declaration.
func localViewPackage(dir, importPath string) (string, string) {
	if module.CheckImportPath(importPath) != nil {
		return "", ""
	}
	for {
		mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil {
			prefix := modfile.ModulePath(mod)
			sub, ok := strings.CutPrefix(importPath, prefix+"/")
			if !ok && importPath != prefix {
				return "", ""
			}
			if importPath == prefix {
				sub = ""
			}
			pkgDir := filepath.Join(dir, filepath.FromSlash(sub))
			files, _ := os.ReadDir(pkgDir)
			for _, entry := range files {
				if entry.IsDir() || filepath.Ext(entry.Name()) != Ext || strings.HasSuffix(entry.Name(), "_test.gox") {
					continue
				}
				f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(pkgDir, entry.Name()), nil, parser.PackageClauseOnly)
				if err == nil {
					return pkgDir, f.Name.Name
				}
			}
			return "", ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ""
		}
		dir = parent
	}
}

func (g *gen) resolveComponents(translated []byte) (map[string]string, error) {
	path, schema, refs := g.path, g.schema, g.components
	f, err := parser.ParseFile(token.NewFileSet(), path, translated, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	local := packageIdentifiers(dir, f.Name.Name, filepath.Base(path), schema)
	local.addFile(f)
	aliases := identifiers{}
	imported := map[string]identifiers{}
	needImports := false
	for ref := range refs {
		if strings.Contains(ref, ".") {
			needImports = true
			break
		}
	}
	if needImports {
		// go list supplies the declared package name even for versioned imports.
		imports := map[string]*ast.ImportSpec{}
		args := []string{"list", "-e", "-find", "-json=ImportPath,Name,Dir", "--"}
		for _, i := range f.Imports {
			if i.Name != nil && (i.Name.Name == "_" || i.Name.Name == "." || i.Name.Name == giodeName || i.Name.Name == fmtName || i.Name.Name == propsName) {
				continue
			}
			p, _ := strconv.Unquote(i.Path.Value)
			args = append(args, p)
			imports[p] = i
		}
		if len(imports) > 0 {
			cmd := exec.Command("go", args...)
			cmd.Dir = dir
			data, _ := cmd.Output()
			dec := json.NewDecoder(bytes.NewReader(data))
			for dec.More() {
				var pkg struct{ ImportPath, Name, Dir string }
				if dec.Decode(&pkg) != nil {
					break
				}
				i := imports[pkg.ImportPath]
				if pkg.Name == "" {
					pkg.Dir, pkg.Name = localViewPackage(dir, pkg.ImportPath)
				}
				if i == nil || pkg.Dir == "" {
					continue
				}
				alias := pkg.Name
				if i.Name != nil {
					alias = i.Name.Name
				}
				for ref := range refs {
					prefix, _, ok := strings.Cut(ref, ".")
					if ok && strings.EqualFold(prefix, alias) {
						aliases[alias] = true
						imported[alias] = packageIdentifiers(pkg.Dir, pkg.Name, "", schema)
						break
					}
				}
			}
		}
	}
	resolved := map[string]string{}
	for tag, offset := range refs {
		var name string
		if prefix, member, ok := strings.Cut(tag, "."); ok {
			alias, e := aliases.lookup(prefix)
			err = e
			if err == nil {
				head, rest, qualified := strings.Cut(member, ".")
				var actual string
				actual, err = imported[alias].lookup(head)
				name = alias + "." + actual
				if qualified {
					name += "." + rest
				}
			}
		} else {
			name, err = local.lookup(tag)
		}
		if err != nil {
			return nil, g.errorf(offset, "%v", err)
		}
		if name != tag {
			resolved[tag] = name
		}
	}
	return resolved, nil
}

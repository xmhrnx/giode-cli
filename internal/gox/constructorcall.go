package gox

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type catalogScope struct {
	pkg              string
	imports          map[string]string
	giode            string
	locals           map[string]bool
	shadowed         map[int]bool
	loaded, siblings bool
	namespaces       map[string]bool
	results          map[string]string
	voidMethods      map[string][]string
}

// catalogTag uses the source import, including its original alias, when the
// tag is qualified. A bare framework tag can also be used without imports.
func (g *gen) catalogTag(tag string, at int) (Constructor, string, bool) {
	prefix, rest, qualified := strings.Cut(tag, ".")
	member := tag
	qualifier := giodeName
	if qualified {
		scope := g.catalogImports()
		if scope.giode != "" && strings.EqualFold(prefix, scope.giode) {
			member, qualifier = rest, scope.giode
		} else if !strings.EqualFold(prefix, "Input") || scope.imports[strings.ToLower(prefix)] != "" {
			return Constructor{}, "", false
		}
	}
	idx, ok := constructorIndex[strings.ToLower(member)]
	if !ok {
		return Constructor{}, "", false
	}
	if intrinsics[strings.ToLower(tag)].fn == "" {
		scope := g.catalogImports()
		if !scope.loaded {
			scope.loaded = true
			scope.readLocals(g.path, g.src, true)
		}
		if scope.shadowed[at] || (qualifier == giodeName && g.localComponent(prefix, qualified)) {
			return Constructor{}, "", false
		}
	}
	return Constructors[idx], qualifier, true
}

func (g *gen) catalogImports() *catalogScope {
	if g.catalog != nil {
		return g.catalog
	}
	scope := &catalogScope{results: make(map[string]string), voidMethods: make(map[string][]string), imports: make(map[string]string), locals: make(map[string]bool), namespaces: make(map[string]bool), shadowed: make(map[int]bool)}
	g.catalog = scope
	f, _ := parser.ParseFile(token.NewFileSet(), g.path, g.src, parser.ImportsOnly)
	if f == nil {
		return scope
	}
	scope.pkg = f.Name.Name
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(p)
		if p == giodePath {
			name = "giode"
		}
		if imp.Name != nil {
			name = imp.Name.Name
		}
		scope.imports[strings.ToLower(name)] = p
		if p == giodePath && name != "." && name != "_" {
			scope.giode = name
		}
	}
	return scope
}

func (g *gen) localComponent(name string, namespace bool) bool {
	scope := g.catalogImports()
	if !scope.siblings {
		scope.siblings = true
		dir := filepath.Dir(g.path)
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			base := entry.Name()
			if entry.IsDir() || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") || base == filepath.Base(g.path) {
				continue
			}
			if ext := filepath.Ext(base); ext != ".go" && ext != Ext {
				continue
			}
			if strings.Contains(base, "_test.") && !strings.Contains(filepath.Base(g.path), "_test.") {
				continue
			}
			file := filepath.Join(dir, base)
			if src, err := os.ReadFile(file); err == nil {
				scope.readLocals(file, src, false)
			}
		}
	}
	key := strings.ToLower(name)
	return scope.locals[key] || namespace && scope.namespaces[key]
}

func (s *catalogScope) readLocals(file string, src []byte, current bool) {
	var probe *tagProbe
	if filepath.Ext(file) == Ext {
		// Replace GOX expressions with an ordinary function call, as the formatter
		// does. Declarations after JSX in a sibling file must remain visible.
		g := newGen(file, src, nil, file)
		g.formatter = &sourceFormatter{prefix: "__gox_tag_", elements: make(map[string]*formatElement)}
		if current {
			probe = &tagProbe{prefix: "__gox_scope_", aliases: s, refs: make(map[*formatElement]int)}
			for bytes.Contains(src, []byte(probe.prefix)) {
				probe.prefix += "_"
			}
			g.probe = probe
		}
		code, _, err := g.goCode(0, false)
		if err != nil {
			return
		}
		src = []byte(code)
	}
	mode := parser.SkipObjectResolution
	if current {
		mode = 0 // bind probe arguments to their Go declarations
	}
	f, _ := parser.ParseFile(token.NewFileSet(), file, src, mode)
	if f == nil || f.Name.Name != s.pkg {
		return
	}
	if probe != nil {
		probe.collect(f, s.shadowed)
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Type.Results != nil {
				s.locals[strings.ToLower(d.Name.Name)] = true
				if d.Type.Results.NumFields() == 1 && d.Type.TypeParams == nil {
					s.results[d.Name.Name] = localType(d.Type.Results.List[0].Type)
				}
			} else if d.Recv != nil && d.Type.Results.NumFields() == 0 {
				receiver := strings.TrimPrefix(localType(d.Recv.List[0].Type), "*")
				if receiver != "" {
					s.voidMethods[receiver] = append(s.voidMethods[receiver], d.Name.Name)
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				v, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				_, functionType := v.Type.(*ast.FuncType)
				for i, id := range v.Names {
					s.namespaces[strings.ToLower(id.Name)] = true
					var functionValue bool
					if i < len(v.Values) {
						switch v.Values[i].(type) {
						case *ast.FuncLit, *ast.Ident, *ast.SelectorExpr:
							functionValue = true
						}
					}
					if functionType || functionValue {
						s.locals[strings.ToLower(id.Name)] = true
					}
				}
			}
		}
	}
}

// localType identifies concrete package types that the translated file can
// name without adding imports. Go handles other custom fluent return types.
func localType(expr ast.Expr) string {
	prefix := ""
	if ptr, ok := expr.(*ast.StarExpr); ok {
		prefix = "*"
		expr = ptr.X
	}
	if id, ok := expr.(*ast.Ident); ok {
		return prefix + id.Name
	}
	return ""
}

func (g *gen) localMethods(tag string, at int) (Constructor, bool) {
	if strings.Contains(tag, ".") {
		return Constructor{}, false
	}
	scope := g.catalogImports()
	if !scope.loaded {
		scope.loaded = true
		scope.readLocals(g.path, g.src, true)
	}
	if scope.shadowed[at] || !g.localComponent(tag, false) {
		return Constructor{}, false
	}
	result := scope.results[tag]
	methods := scope.voidMethods[strings.TrimPrefix(result, "*")]
	return Constructor{Result: result, Void: methods}, len(methods) > 0
}

// The masking pass records one identifier lookup per tag. Go's parser binds
// those identifiers in the surrounding lexical scope, including short
// declarations and function parameters which shadow framework imports.
type tagProbe struct {
	prefix  string
	aliases *catalogScope
	refs    map[*formatElement]int
}

func (p *tagProbe) call(el *formatElement) string {
	head, _, qualified := strings.Cut(el.tag, ".")
	if qualified && strings.EqualFold(head, p.aliases.giode) {
		head = p.aliases.giode
	}
	if token.IsKeyword(head) {
		head = "_"
	}
	args := []string{head}
	for _, attr := range el.attrs {
		if strings.Contains(attr.part.code, p.prefix) {
			// Preserve lexical scopes inside callbacks supplied as attributes.
			value := attr.part.code
			if attr.part.sugar {
				value = "struct{}{" + value + "}"
			}
			args = append(args, value)
		}
	}
	for _, child := range el.children {
		if child.element != nil {
			args = append(args, p.call(child.element))
		} else if child.kind != textPart && strings.Contains(child.code, p.prefix) {
			args = append(args, child.code)
		}
	}
	return p.prefix + strconv.Itoa(p.refs[el]) + "(" + strings.Join(args, ",") + ")"
}

func (p *tagProbe) collect(f *ast.File, shadowed map[int]bool) {
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok || !strings.HasPrefix(id.Name, p.prefix) {
			return true
		}
		ref, ok := call.Args[0].(*ast.Ident)
		if !ok || ref.Obj == nil {
			return true
		}
		// Package-level names are handled by localComponent across files.
		// In particular, "var menu = <menu/>" can construct its initializer.
		if f.Scope.Lookup(ref.Name) != ref.Obj {
			at, err := strconv.Atoi(strings.TrimPrefix(id.Name, p.prefix))
			if err == nil {
				shadowed[at] = true
			}
		}
		return true
	})
}

// catalogCall consumes constructor properties, leaving fluent method attributes
// on the node in source order. Existing primitive calls keep their established
// validation and text handling unless a named constructor property is supplied.
func (g *gen) catalogCall(n *node) (string, bool, error) {
	c, pkg, ok := g.catalogTag(n.tag, n.at)
	if !ok {
		return "", false, nil
	}
	properties := make(map[string]part)
	methods := n.methods[:0]
	for _, attr := range n.methods {
		name := c.parameter(attr.name)
		if name == "" {
			methods = append(methods, attr)
			continue
		}
		if isEmptyGo(attr.part.code) {
			return "", true, g.errorf(attr.part.at, "%s needs a value on <%s>", name, n.tag)
		}
		if _, duplicate := properties[name]; duplicate {
			return "", true, g.errorf(attr.part.at, "%s given twice on <%s>", name, n.tag)
		}
		properties[name] = attr.part
	}
	n.methods = methods
	if pkg == giodeName && intrinsics[n.tag].fn != "" && len(properties) == 0 {
		return "", false, nil
	}
	if pkg == giodeName {
		g.usedGiode = true
	}
	fn := pkg + "." + c.Name
	var styled string
	if n.style != nil && c.StyleIndex < 0 {
		setter := "Style"
		if !slices.Contains(c.Fluent, setter) {
			setter = "Styles"
		}
		if !slices.Contains(c.Fluent, setter) {
			return "", true, g.errorf(n.style.at, "<%s> does not take a style argument", n.tag)
		}
		value, err := g.style(*n.style)
		if err != nil {
			return "", true, err
		}
		styled = "." + setter + "(" + value + ")"
	}
	if n.props != nil {
		if len(properties) != 0 {
			return "", true, g.errorf(n.props.at, "<%s> cannot combine positional props with named constructor arguments", n.tag)
		}
		// props contains raw Go arguments, possibly several expressions or a
		// slice expansion. Qualified tags previously called the Go API directly.
		args := []string{g.expr(*n.props)}
		if n.style != nil && c.StyleIndex >= 0 {
			st, err := g.style(*n.style)
			if err != nil {
				return "", true, err
			}
			args = append(args, st)
		}
		kids, err := g.kids(n)
		if err != nil {
			return "", true, err
		}
		return fn + "(" + strings.Join(append(args, kids...), ", ") + ")" + styled, true, nil
	}
	args, err := g.constructorArgs(n, c, pkg, properties)
	if err != nil {
		return "", true, err
	}
	return fn + "(" + strings.Join(args, ", ") + ")" + styled, true, nil
}

func (c Constructor) parameter(name string) string {
	for _, param := range c.Params {
		if strings.EqualFold(name, param) {
			return param
		}
	}
	if strings.EqualFold(name, c.Variadic) {
		return c.Variadic
	}
	return ""
}

func (g *gen) constructorArgs(n *node, c Constructor, pkg string, properties map[string]part) ([]string, error) {
	var args []string
	usedChildren := false
	if c.Name == "SplitPane" && len(n.children) > 0 {
		if _, namedFirst := properties["first"]; namedFirst {
			return nil, g.errorf(n.at, "<%s> takes first and second or two children", n.tag)
		}
		if _, namedSecond := properties["second"]; namedSecond {
			return nil, g.errorf(n.at, "<%s> takes first and second or two children", n.tag)
		}
		if len(n.children) != 2 || n.children[0].kind == spreadPart || n.children[1].kind == spreadPart {
			return nil, g.errorf(n.at, "<%s> needs two child elements", n.tag)
		}
		kids, err := g.kids(n)
		if err != nil {
			return nil, err
		}
		for i, field := range c.Params {
			properties[field] = part{at: n.children[i].at, code: "func() " + pkg + ".Element { return " + kids[i] + " }"}
		}
		usedChildren = true
	}
	for i := 0; i <= len(c.Params); i++ {
		if c.StyleIndex == i {
			if n.style != nil {
				st, err := g.style(*n.style)
				if err != nil {
					return nil, err
				}
				args = append(args, st)
			} else if c.StyleRequired {
				args = append(args, pkg+".Styles{}")
			}
		}
		if i == len(c.Params) {
			break
		}
		field := c.Params[i]
		if value, ok := properties[field]; ok {
			args = append(args, g.expr(value))
			continue
		}
		switch {
		case field == c.Text:
			text, err := g.text(n)
			if err != nil {
				return nil, err
			}
			args = append(args, text)
			usedChildren = len(n.children) > 0
		case field == c.Child && len(n.children) == 1 && n.children[0].kind != spreadPart:
			kids, err := g.kids(n)
			if err != nil {
				return nil, err
			}
			child := kids[0]
			if c.ChildView {
				argType := ""
				if c.State != "" {
					argType = pkg + "." + c.State
				}
				child = "func(" + argType + ") " + pkg + ".Element { return " + child + " }"
			}
			args = append(args, child)
			usedChildren = true
		default:
			return nil, g.errorf(n.at+1, "<%s> needs %s={...}", n.tag, field)
		}
	}
	if value, ok := properties[c.Variadic]; ok {
		if len(n.children) > 0 && !usedChildren {
			return nil, g.errorf(value.at, "<%s> takes %s or children, not both", n.tag, c.Variadic)
		}
		args = append(args, g.expr(value)+"...")
	} else if len(n.children) > 0 && !usedChildren {
		if c.Variadic == "" {
			return nil, g.errorf(n.children[0].at, "<%s> has unexpected children", n.tag)
		}
		elType := pkg + ".Element"
		switch c.Name {
		case "Tabs":
			elType = pkg + ".Tab"
		case "RichText":
			elType = pkg + ".RichTextSpan"
		case "Responsive":
			elType = pkg + ".Breakpoint"
		case "CommandPalette":
			elType = pkg + ".PaletteCommand"
		case "NewRouter":
			elType = pkg + ".Route"
		case "Input.Select", "Input.Segmented":
			elType = "string"
		case "Memo":
			elType = "any"
		case "Markdown":
			elType = pkg + ".MarkdownOptions"
		}
		kids, err := g.typedKids(n, elType)
		if err != nil {
			return nil, err
		}
		args = append(args, kids...)
	}
	return args, nil
}

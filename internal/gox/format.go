package gox

import (
	"bytes"
	"fmt"
	"go/format"
	"go/scanner"
	"go/token"
	"strconv"
	"strings"
)

// Format formats GOX source while preserving element names, comments and
// significant text whitespace. It needs no project, style schema or type info.
func Format(name string, src []byte) ([]byte, error) {
	prefix := "__gox_element_"
	for bytes.Contains(src, []byte(prefix)) {
		prefix += "_"
	}
	f := &sourceFormatter{prefix: prefix, elements: make(map[string]*formatElement)}
	g := newGen(name, src, nil, name)
	g.formatter = f
	code, _, err := g.goCode(0, false)
	if err != nil {
		return nil, err
	}
	out, err := format.Source([]byte(code))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	result, err := f.restore(string(out), "")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return []byte(result), nil
}

type sourceFormatter struct {
	prefix   string
	elements map[string]*formatElement
}

type formatElement struct {
	tag, closeTag string
	selfClosing   bool
	attrs         []formatAttribute
	children      []formatChild
}

type formatAttribute struct {
	name string
	part part
}

type formatChild struct {
	element *formatElement
	kind    partKind
	code    string
}

// mask substitutes an empty call for an element in a Go expression. The
// placeholder prefix never occurs in the source, including in its comments.
func (f *sourceFormatter) mask(el *formatElement) string {
	name := f.prefix + strconv.Itoa(len(f.elements))
	f.elements[name] = el
	if el.multiline() {
		return " " + name + "(\n) "
	}
	return " " + name + "() "
}

func (f *sourceFormatter) restore(src, firstIndent string) (string, error) {
	if !strings.Contains(src, f.prefix) {
		return src, nil
	}
	var b strings.Builder
	last := 0
	tokens := scanGo(src)
	for {
		pos, tok, lit := tokens.Scan()
		if tok == token.EOF {
			break
		}
		el := f.elements[lit]
		if tok != token.IDENT || el == nil {
			continue
		}
		at := int(pos) - 1
		start := strings.LastIndexByte(src[:at], '\n') + 1
		line := src[start:at]
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if start == 0 {
			indent = firstIndent + indent
		}
		b.WriteString(src[last:at])
		if err := f.writeElement(&b, el, indent); err != nil {
			return "", err
		}
		// gofmt collapses the empty call, even when its original line
		// break made it lay out an enclosing Go block on separate lines.
		last = at + len(lit) + len("()")
	}
	b.WriteString(src[last:])
	return b.String(), nil
}

func (f *sourceFormatter) writeElement(b *strings.Builder, el *formatElement, indent string) error {
	b.WriteByte('<')
	b.WriteString(el.tag)
	for _, attr := range el.attrs {
		b.WriteByte(' ')
		b.WriteString(attr.name)
		b.WriteString("={")
		form := goExpression
		switch {
		case attr.part.sugar:
			form = styleFields
		case attr.name == "props":
			form = arguments
		}
		expr, err := f.expression(attr.part.code, indent, form)
		if err != nil {
			return fmt.Errorf("<%s> %s: %w", el.tag, attr.name, err)
		}
		b.WriteString(expr)
		b.WriteByte('}')
	}
	if el.selfClosing {
		b.WriteString(" />")
		return nil
	}
	b.WriteByte('>')

	preserveText := el.inlineChildren()
	block := !preserveText && !el.singleInterpolation()
	childIndent := indent
	if block {
		childIndent += "\t"
	}
	wroteChild := false
	for _, child := range el.children {
		if !preserveText && child.element == nil && child.kind == textPart {
			continue
		}
		if block {
			b.WriteByte('\n')
			b.WriteString(childIndent)
		}
		if err := f.writeChild(b, child, childIndent); err != nil {
			return err
		}
		wroteChild = true
	}
	if block && wroteChild {
		b.WriteByte('\n')
		b.WriteString(indent)
	}
	b.WriteString("</")
	b.WriteString(el.closeTag)
	b.WriteByte('>')
	return nil
}

// A newline beside literal text may add or remove a space. Preserve
// original text spans in mixed content and in textual elements.
func (el *formatElement) inlineChildren() bool {
	if intrinsics[strings.ToLower(el.tag)].shape == textual {
		return true
	}
	for _, child := range el.children {
		if child.element == nil && child.kind == textPart && jsxText(child.code) != "" {
			return true
		}
	}
	return false
}

func (el *formatElement) multilineAttributes() bool {
	for _, attr := range el.attrs {
		if strings.ContainsRune(attr.part.code, '\n') {
			return true
		}
	}
	return false
}

// singleInterpolation allows a lone Go child to sit between the tags,
// ignoring indentation-only spans between it and the tags.
func (el *formatElement) singleInterpolation() bool {
	if el.multilineAttributes() {
		return false
	}
	found := false
	for _, child := range el.children {
		if child.element != nil {
			return false
		}
		if child.kind == textPart {
			if jsxText(child.code) != "" {
				return false
			}
			continue
		}
		if found || strings.ContainsRune(strings.TrimSpace(child.code), '\n') || isEmptyGo(child.code) {
			return false
		}
		found = true
	}
	return found
}

func (el *formatElement) multiline() bool {
	if el.multilineAttributes() {
		return true
	}
	inline := el.inlineChildren()
	if !inline && el.singleInterpolation() {
		return false
	}
	for _, child := range el.children {
		if child.element != nil && (!inline || child.element.multiline()) {
			return true
		}
		if child.element == nil && (child.kind != textPart && !inline || strings.ContainsRune(child.code, '\n')) {
			return true
		}
	}
	return false
}

func (f *sourceFormatter) writeChild(b *strings.Builder, child formatChild, indent string) error {
	if child.element != nil {
		return f.writeElement(b, child.element, indent)
	}
	if child.kind == textPart {
		b.WriteString(child.code)
		return nil
	}
	expr, err := f.expression(child.code, indent, goExpression)
	if err != nil {
		return err
	}
	b.WriteByte('{')
	if child.kind == spreadPart {
		b.WriteString("...")
	}
	b.WriteString(expr)
	b.WriteByte('}')
	return nil
}

type expressionForm uint8

const (
	goExpression expressionForm = iota
	styleFields
	arguments
)

// expression uses a synthetic Go declaration so gofmt has enough context to
// format an expression, shorthand style literal, or component argument list.
func (f *sourceFormatter) expression(code, indent string, form expressionForm) (string, error) {
	if form == goExpression && isEmptyGo(code) {
		// Comment-only children are legal. Keep their original lines,
		// including a newline needed after a // comment.
		return code, nil
	}
	prefix := "var _ = "
	var suffix string
	switch form {
	case styleFields:
		prefix += "struct{}"
		code = "{" + styleWithTrailingComma(code) + "}"
	case arguments:
		prefix += "__gox_arguments("
		code = strings.TrimSpace(code)
		if endsInLineComment(code) {
			code += "\n"
		}
		suffix = ")"
	default:
		code = strings.TrimSpace(code)
	}
	formatted, err := format.Source([]byte(prefix + code + suffix + "\n"))
	if err != nil {
		return "", err
	}
	out := strings.TrimRight(strings.TrimPrefix(string(formatted), prefix), " \t\r\n")
	out = strings.TrimRight(strings.TrimSuffix(out, suffix), " \t\r\n")
	out = indentGo(out, indent)
	if endsInLineComment(out) {
		out += "\n" + indent
	}
	return f.restore(out, indent)
}

// A multiline GOX style list can omit the final comma even though the
// synthetic Go literal requires it. Insert it before the closing newline.
func styleWithTrailingComma(code string) string {
	if !strings.ContainsRune(code, '\n') {
		return code
	}
	tokens := scanGo(code)
	last, end := token.ILLEGAL, 0
	for {
		pos, tok, lit := tokens.Scan()
		switch tok {
		case token.EOF:
			if last != token.ILLEGAL && last != token.COMMA && strings.ContainsRune(code[end:], '\n') {
				return code[:end] + "," + code[end:]
			}
			return code
		case token.COMMENT, token.SEMICOLON:
		default:
			if lit == "" {
				lit = tok.String()
			}
			end = int(pos) - 1 + len(lit)
			if tok == token.STRING && strings.HasPrefix(lit, "`") {
				start := int(pos) - 1
				end = start + 2 + strings.IndexByte(code[start+1:], '`')
			}
			last = tok
		}
	}
}

// indentGo leaves the contents of multiline strings and comments untouched.
func indentGo(src, indent string) string {
	if indent == "" || !strings.ContainsRune(src, '\n') {
		return src
	}
	tokens := scanGo(src)
	var b strings.Builder
	start := 0
	for {
		pos, tok, lit := tokens.Scan()
		if tok == token.EOF {
			break
		}
		if (tok != token.STRING && tok != token.COMMENT) || !strings.ContainsRune(lit, '\n') {
			continue
		}
		at := int(pos) - 1
		b.WriteString(strings.ReplaceAll(src[start:at], "\n", "\n"+indent))
		// Scanner omits CR from literal values, so find the literal end
		// in the original string rather than using len(lit).
		end := "`"
		if tok == token.COMMENT {
			end = "*/"
		}
		start = at + 1 + strings.Index(src[at+1:], end) + len(end)
		b.WriteString(src[at:start])
	}
	b.WriteString(strings.ReplaceAll(src[start:], "\n", "\n"+indent))
	return b.String()
}

func endsInLineComment(src string) bool {
	if !strings.Contains(src, "//") {
		return false
	}
	tokens := scanGo(src)
	var last string
	for {
		_, tok, lit := tokens.Scan()
		switch tok {
		case token.EOF:
			return strings.HasPrefix(last, "//")
		case token.SEMICOLON:
		default:
			last = lit
		}
	}
}

func scanGo(src string) *scanner.Scanner {
	file := token.NewFileSet().AddFile("", -1, len(src))
	s := new(scanner.Scanner)
	s.Init(file, []byte(src), nil, scanner.ScanComments)
	return s
}

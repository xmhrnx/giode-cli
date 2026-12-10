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
	var result strings.Builder
	if err := f.restore(&result, string(out)); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return []byte(result.String()), nil
}

type sourceFormatter struct {
	prefix   string
	elements map[string]*formatElement
}

type formatElement struct {
	tag, closeTag string
	selfClosing   bool
	breakAttrs    bool
	attrs         []namedAttribute
	children      []formatChild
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

func (f *sourceFormatter) restore(b *strings.Builder, src string) error {
	if !strings.Contains(src, f.prefix) {
		b.WriteString(src)
		return nil
	}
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
		b.WriteString(src[last:at])
		if err := f.writeElement(b, el); err != nil {
			return err
		}
		// gofmt collapses the empty call, even when its original line
		// break made it lay out an enclosing Go block on separate lines.
		last = at + len(lit) + len("()")
	}
	b.WriteString(src[last:])
	return nil
}

// elementIndent uses the opening tag's column, including any preceding Go
// code or already-restored markup. Keep tabs so columns line up at any tab size.
func elementIndent(output string) string {
	line := output[strings.LastIndexByte(output, '\n')+1:]
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		return ' '
	}, line)
}

func (f *sourceFormatter) writeElement(b *strings.Builder, el *formatElement) error {
	indent := elementIndent(b.String())
	b.WriteByte('<')
	b.WriteString(el.tag)
	attrIndent := indent
	if el.breakAttrs {
		attrIndent = "\t" + indent
	}
	for _, attr := range el.attrs {
		if el.breakAttrs {
			b.WriteByte('\n')
			b.WriteString(attrIndent)
		} else {
			b.WriteByte(' ')
		}
		b.WriteString(attr.name)
		if attr.part.shorthand {
			continue
		}
		if attr.part.literal != "" {
			b.WriteByte('=')
			b.WriteString(attr.part.literal)
			continue
		}
		b.WriteString("={")
		form := goExpression
		switch {
		case attr.part.sugar:
			form = styleFields
		case attr.name != "style" && attr.name != "if":
			form = arguments
		}
		if err := f.writeExpression(b, attr.part.code, attrIndent, form); err != nil {
			return fmt.Errorf("<%s> %s: %w", el.tag, attr.name, err)
		}
		b.WriteByte('}')
	}
	if el.breakAttrs {
		b.WriteByte('\n')
		b.WriteString(indent)
	}
	if el.selfClosing {
		if !el.breakAttrs {
			b.WriteByte(' ')
		}
		b.WriteString("/>")
		return nil
	}
	b.WriteByte('>')

	preserveText := el.inlineChildren()
	block := !preserveText && !el.singleInterpolation()
	childIndent := indent
	if block {
		childIndent = "\t" + indent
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
	if el.breakAttrs {
		return true
	}
	for _, attr := range el.attrs {
		if strings.ContainsRune(attr.part.code, '\n') {
			return true
		}
	}
	return false
}

// singleInterpolation keeps a lone Go child inline when it was already
// on the same line as its tags.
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
			if strings.ContainsRune(child.code, '\n') || jsxText(child.code) != "" {
				return false
			}
			continue
		}
		if found || strings.ContainsRune(child.code, '\n') || isEmptyGo(child.code) {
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
		return f.writeElement(b, child.element)
	}
	if child.kind == textPart {
		b.WriteString(child.code)
		return nil
	}
	b.WriteByte('{')
	if child.kind == spreadPart {
		b.WriteString("...")
	}
	if err := f.writeExpression(b, child.code, indent, goExpression); err != nil {
		return err
	}
	b.WriteByte('}')
	return nil
}

type expressionForm uint8

const (
	goExpression expressionForm = iota
	styleFields
	arguments
)

// writeExpression uses a synthetic Go declaration so gofmt has enough context to
// format an expression, shorthand style literal, or component argument list.
func (f *sourceFormatter) writeExpression(b *strings.Builder, code, indent string, form expressionForm) error {
	if form == goExpression && isEmptyGo(code) {
		// Comment-only children are legal. Keep their original lines,
		// including a newline needed after a // comment.
		b.WriteString(code)
		return nil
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
		return err
	}
	out := strings.TrimRight(strings.TrimPrefix(string(formatted), prefix), " \t\r\n")
	out = strings.TrimRight(strings.TrimSuffix(out, suffix), " \t\r\n")
	out = indentGo(out, indent)
	if endsInLineComment(out) {
		out += "\n" + indent
	}
	return f.restore(b, out)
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
		writeGoLines(&b, src[start:at], indent)
		// Scanner omits CR from literal values, so find the literal end
		// in the original string rather than using len(lit).
		end := "`"
		if tok == token.COMMENT {
			end = "*/"
		}
		start = at + 1 + strings.Index(src[at+1:], end) + len(end)
		b.WriteString(src[at:start])
	}
	writeGoLines(&b, src[start:], indent)
	return b.String()
}

// Write the Go continuation's tabs before the column-alignment spaces,
// so a tab adds a full indent instead of advancing to the next tab stop.
func writeGoLines(b *strings.Builder, src, indent string) {
	lines := strings.Split(src, "\n")
	b.WriteString(lines[0])
	for i, line := range lines[1:] {
		b.WriteByte('\n')
		if line == "" && i < len(lines)-2 {
			continue
		}
		tabs := len(line) - len(strings.TrimLeft(line, "\t"))
		b.WriteString(line[:tabs])
		b.WriteString(indent)
		b.WriteString(line[tabs:])
	}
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

package lsp

import (
	"fmt"
	"strings"

	"github.com/xmhrnx/giode-cli/internal/gox"
)

// The parts of a .gox file the server answers for itself: tag names,
// attributes and style={{...}}. These are found by looking at the text
// around the cursor, since the file is often incomplete while it's typed.

// styleCtx is the cursor's place in a style={{...}} literal.
type styleCtx struct {
	key      string // the field name, when the cursor is in its value
	inValue  bool   // after the field's colon
	inString bool   // inside a string literal in the value
	start    int    // offset where the word or string content being typed starts
}

// styleAt reports where off is in the style={{...}} around it, if any.
func styleAt(s string, off int) (styleCtx, bool) {
	open := strings.LastIndex(s[:off], "style={{")
	if open < 0 {
		return styleCtx{}, false
	}
	i := open + len("style={{")
	depth := 0
	sep := i    // start of the current Name: value entry
	colon := -1 // its top-level colon
	strAt := -1 // content start of the string the cursor is in
	for i < off {
		switch c := s[i]; c {
		case '"', '\'', '`':
			end := skipLiteral(s, i)
			if end > off {
				if depth == 0 && c != '\'' {
					strAt = i + 1
				}
				i = off
				continue
			}
			i = end
			continue
		case '/':
			if i+1 < len(s) && (s[i+1] == '/' || s[i+1] == '*') {
				end := skipComment(s, i)
				if end > off {
					return styleCtx{}, false
				}
				i = end
				continue
			}
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
			if depth < 0 {
				return styleCtx{}, false // the literal is closed
			}
		case ',':
			if depth == 0 {
				sep, colon = i+1, -1
			}
		case ':':
			if depth == 0 && colon < 0 {
				colon = i
			}
		}
		i++
	}
	if depth != 0 && strAt < 0 {
		return styleCtx{}, false // inside a nested expression
	}
	if colon < 0 {
		return styleCtx{start: wordStart(s, off)}, true
	}
	ctx := styleCtx{key: strings.TrimSpace(s[sep:colon]), inValue: true}
	if strAt >= 0 {
		ctx.inString, ctx.start = true, strAt
	} else {
		ctx.start = wordStart(s, off)
	}
	return ctx, true
}

// skipLiteral returns the offset after the string, raw string or rune
// literal starting at i, or len(s) when it isn't closed.
func skipLiteral(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch {
		case s[j] == '\\' && q != '`':
			j++
		case s[j] == q:
			return j + 1
		case s[j] == '\n' && q != '`':
			return j
		}
	}
	return len(s)
}

// skipComment returns the offset after the comment starting at i.
func skipComment(s string, i int) int {
	if s[i+1] == '/' {
		if j := strings.IndexByte(s[i:], '\n'); j >= 0 {
			return i + j
		}
		return len(s)
	}
	if j := strings.Index(s[i+2:], "*/"); j >= 0 {
		return i + 2 + j + 2
	}
	return len(s)
}

// wordStart returns the start of the identifier ending at off.
func wordStart(s string, off int) int {
	i := off
	for i > 0 && isWordByte(s[i-1]) {
		i--
	}
	return i
}

// wordAt returns the identifier around off.
func wordAt(s string, off int) (string, int) {
	i := wordStart(s, off)
	j := off
	for j < len(s) && isWordByte(s[j]) {
		j++
	}
	return s[i:j], i
}

// tagAt reports whether off is in a tag name: after "<" or "</" where an
// element can start. It returns where the name starts and whether it's
// a closing tag.
func tagAt(s string, off int) (start int, closing, ok bool) {
	start = wordStart(s, off)
	for start > 0 && s[start-1] == '.' {
		part := wordStart(s, start-1)
		if part == start-1 {
			break
		}
		start = part
	}
	i := start
	if i > 0 && s[i-1] == '/' {
		closing = true
		i--
	}
	if i == 0 || s[i-1] != '<' {
		return 0, false, false
	}
	if closing {
		return start, true, true
	}
	// "a <b" compares; "return <b", "(<b" and a child "<b" start an
	// element.
	j := i - 1
	for j > 0 && (s[j-1] == ' ' || s[j-1] == '\t') {
		j--
	}
	if j == 0 || s[j-1] == '\n' || s[j-1] == '\r' {
		return start, false, true
	}
	switch s[j-1] {
	case '=', '(', ',', '{', '[', ':', '>', '}', ';', '!', '&', '|':
		return start, false, true
	}
	if w, _ := wordAt(s, j); w == "return" {
		return start, false, true
	}
	return 0, false, false
}

// attrAt reports whether off is where an attribute's name goes, inside
// the start tag of an element; it returns the tag's name.
func attrAt(s string, off int) (string, bool) {
	start := wordStart(s, off)
	if start == 0 || (s[start-1] != ' ' && s[start-1] != '\t' && s[start-1] != '\n') {
		return "", false
	}
	depth := 0
	for i := start - 1; i >= 0 && start-i < 4000; i-- {
		switch s[i] {
		case '}':
			depth++
		case '{':
			depth--
			if depth < 0 {
				return "", false
			}
		case '>':
			if depth == 0 {
				return "", false
			}
		case '<':
			if depth == 0 {
				name, _ := tagName(s, i+1)
				if name == "" {
					return "", false
				}
				if _, _, ok := tagAt(s, i+1+len(name)); !ok {
					return "", false
				}
				return name, true
			}
		}
	}
	return "", false
}

// tagName returns the tag name starting at i: an identifier, maybe
// qualified (ui.Panel).
func tagName(s string, i int) (string, int) {
	j := i
	for j < len(s) && (isWordByte(s[j]) || s[j] == '.' && j > i) {
		j++
	}
	return s[i:j], j
}

// completions returns the server's own completions at off, and whether
// the place is one it answers for (when it isn't, gopls is asked).
func (s *Server) completions(d *document, off int) (*completionList, bool) {
	src := d.text.s
	if ctx, ok := styleAt(src, off); ok {
		return s.styleCompletions(d, ctx, off)
	}
	if start, closing, ok := tagAt(src, off); ok {
		if prefix := src[start:off]; prefix != "" && !isLower(prefix[0]) {
			return nil, false // a component: Go's
		}
		return s.tagCompletions(d, start, off, closing), true
	}
	if tag, ok := attrAt(src, off); ok {
		return s.attrCompletions(d, tag, wordStart(src, off), off), true
	}
	return nil, false
}

func isLower(c byte) bool { return c >= 'a' && c <= 'z' }

func (s *Server) styleCompletions(d *document, ctx styleCtx, off int) (*completionList, bool) {
	schema := s.schemaFor(d.path)
	rng := lspRange{Start: d.text.position(ctx.start), End: d.text.position(off)}
	list := &completionList{Items: []completionItem{}}
	if !ctx.inValue {
		for _, f := range schema.Fields {
			item := completionItem{
				Label:         f.Name,
				Kind:          kindProperty,
				Detail:        f.Takes(),
				Documentation: fieldDoc(&f),
				TextEdit:      &textEdit{Range: rng, NewText: f.Name + ": "},
			}
			if s.snippets && len(f.Values) > 0 && f.Kind == "enum" {
				item.InsertTextFormat = formatSnippet
				item.TextEdit.NewText = f.Name + `: "$1"`
			}
			list.Items = append(list.Items, item)
		}
		return list, true
	}
	f, ok := schema.Field(ctx.key)
	if !ok {
		return list, true
	}
	values := valuesOf(f)
	if !ctx.inString {
		if ctx.start != off || len(values) == 0 {
			return nil, false // a Go expression
		}
	}
	for i, v := range values {
		text := v.Value
		if !ctx.inString {
			text = `"` + text + `"`
		}
		list.Items = append(list.Items, completionItem{
			Label:         text,
			Kind:          kindEnumValue,
			Documentation: markdown(v.Doc),
			SortText:      fmt.Sprintf("%03d", i),
			FilterText:    text,
			TextEdit:      &textEdit{Range: rng, NewText: text},
		})
	}
	return list, true
}

// valuesOf returns what to suggest inside a field's string.
func valuesOf(f *gox.SchemaField) []gox.SchemaValue {
	switch f.Kind {
	case "enum":
		return f.Values
	case "size":
		return []gox.SchemaValue{
			{Value: "fill", Doc: "Takes the space there is."},
			{Value: "50%", Doc: "A percentage of the space there is."},
		}
	case "transition":
		var vs []gox.SchemaValue
		for _, e := range f.Values {
			vs = append(vs, gox.SchemaValue{Value: "200ms " + e.Value, Doc: e.Doc})
		}
		return vs
	}
	return nil
}

func (s *Server) tagCompletions(d *document, start, off int, closing bool) *completionList {
	rng := lspRange{Start: d.text.position(start), End: d.text.position(off)}
	list := &completionList{Items: []completionItem{}}
	for _, t := range gox.Tags {
		item := completionItem{
			Label:         t.Name,
			Kind:          kindClass,
			Documentation: markdown(t.Doc),
			TextEdit:      &textEdit{Range: rng, NewText: t.Name},
		}
		if closing {
			item.TextEdit.NewText = t.Name + ">"
		} else if s.snippets {
			item.InsertTextFormat = formatSnippet
			switch t.Name {
			case "divider":
				item.TextEdit.NewText = "divider/>"
			case "image", "canvas":
				item.TextEdit.NewText = t.Name + " props={$1}/>"
			case "visible":
				item.TextEdit.NewText = "visible if={$1}>\n\t$0\n</visible>"
			default:
				item.TextEdit.NewText = t.Name + ">$0</" + t.Name + ">"
			}
		}
		list.Items = append(list.Items, item)
	}
	return list
}

var attrDocs = map[string]string{
	"style":   "The element's `giode.Styles`: `style={{Gap: 8, Align: \"center\"}}`, or `style={st}` for a value.",
	"props":   "What the element or component takes before its style: `props={title}`, or several, `props={title, count}`.",
	"if":      "The condition `<visible>` shows its children on.",
	"onClick": "Registers a click handler. `<button onClick={save}>Save</button>` calls `Button(\"Save\").OnClick(save)`.",
}

func (s *Server) attrCompletions(d *document, tag string, start, off int) *completionList {
	rng := lspRange{Start: d.text.position(start), End: d.text.position(off)}
	names := []string{"style", "props"}
	if strings.EqualFold(tag, "visible") {
		names = []string{"if"}
	} else if strings.EqualFold(tag, "button") {
		names = append(names, "onClick")
	}
	list := &completionList{Items: []completionItem{}}
	for _, n := range names {
		item := completionItem{
			Label:         n,
			Kind:          kindProperty,
			Documentation: markdown(attrDocs[n]),
			TextEdit:      &textEdit{Range: rng, NewText: n + "={}"},
		}
		if s.snippets {
			item.InsertTextFormat = formatSnippet
			item.TextEdit.NewText = n + "={$1}"
			if n == "style" {
				item.TextEdit.NewText = "style={{$1}}"
			}
		}
		list.Items = append(list.Items, item)
	}
	return list
}

// hoverAt returns the server's own hover at off, if it has one.
func (s *Server) hoverAt(d *document, off int) (*hover, bool) {
	src := d.text.s
	word, start := wordAt(src, off)
	rng := &lspRange{Start: d.text.position(start), End: d.text.position(start + len(word))}
	if ctx, ok := styleAt(src, off); ok {
		schema := s.schemaFor(d.path)
		if !ctx.inValue && word != "" {
			if f, ok := schema.Field(word); ok {
				return &hover{Contents: *fieldDoc(f), Range: rng}, true
			}
		}
		if ctx.inString {
			if f, ok := schema.Field(ctx.key); ok {
				end := skipLiteral(src, ctx.start-1)
				val := strings.TrimSuffix(src[ctx.start:end], src[ctx.start-1:ctx.start])
				for _, v := range f.Values {
					if v.Value == val && v.Doc != "" {
						r := &lspRange{Start: d.text.position(ctx.start - 1), End: d.text.position(end)}
						return &hover{Contents: *markdown(v.Doc), Range: r}, true
					}
				}
			}
			return nil, true
		}
		return nil, false
	}
	if word != "" && start > 0 && (src[start-1] == '<' || src[start-1] == '/' && start > 1 && src[start-2] == '<') {
		for _, t := range gox.Tags {
			if strings.EqualFold(t.Name, word) {
				return &hover{Contents: *markdown("**<" + t.Name + ">**\n\n" + t.Doc), Range: rng}, true
			}
		}
		return nil, false
	}
	if doc, ok := attrDocs[word]; ok && start+len(word) < len(src) && src[start+len(word)] == '=' {
		if _, ok := attrAt(src, start); ok {
			return &hover{Contents: *markdown(doc), Range: rng}, true
		}
	}
	return nil, false
}

func fieldDoc(f *gox.SchemaField) *markupContent {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**", f.Name)
	if f.Type != "" {
		fmt.Fprintf(&b, " `properties.%s`", f.Type)
	}
	b.WriteString("\n\n")
	if f.Doc != "" {
		b.WriteString(f.Doc + "\n\n")
	}
	if f.Kind != "enum" {
		b.WriteString("Takes " + f.Takes() + ".")
	} else {
		b.WriteString("One of:\n")
		for _, v := range f.Values {
			fmt.Fprintf(&b, "\n- `%q`", v.Value)
			if v.Doc != "" {
				b.WriteString(": " + v.Doc)
			}
		}
	}
	return markdown(b.String())
}

func markdown(s string) *markupContent {
	if s == "" {
		return nil
	}
	return &markupContent{Kind: "markdown", Value: s}
}

package lsp

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xmhrnx/giode-cli/internal/gox"
)

// at returns s without its "|" and the offset the "|" was at.
func at(s string) (string, int) {
	i := strings.Index(s, "|")
	return s[:i] + s[i+1:], i
}

func TestStyleAt(t *testing.T) {
	for _, c := range []struct {
		src            string
		ok, val, inStr bool
		key            string
	}{
		{`x := <box style={{Ga|}}/>`, true, false, false, ""},
		{`x := <box style={{Gap: 8, |}}/>`, true, false, false, ""},
		{`x := <box style={{Align: "ce|"}}/>`, true, true, true, "Align"},
		{`x := <box style={{Gap: 8, Align: |}}/>`, true, true, false, "Align"},
		{`x := <box style={{Gap: f(a, |)}}/>`, false, false, false, ""},
		{`x := <box style={{Gap: 8}}>|</box>`, false, false, false, ""},
		{`x := <box>|</box>`, false, false, false, ""},
		{"x := <box style={{\n\tPadding: 8,\n\tJustify: \"|\"}}/>", true, true, true, "Justify"},
	} {
		src, off := at(c.src)
		ctx, ok := styleAt(src, off)
		if ok != c.ok || ok && (ctx.inValue != c.val || ctx.inString != c.inStr || ctx.key != c.key) {
			t.Errorf("%s: got %+v %v", c.src, ctx, ok)
		}
	}
}

func TestTagAndAttrAt(t *testing.T) {
	for _, c := range []struct {
		src     string
		ok, cls bool
	}{
		{"return <st|", true, false},
		{"x := <|", true, false},
		{"\t\t<te|", true, false},
		{"<stack><te|", true, false},
		{"<stack></st|", true, true},
		{"if a <b|", false, false},
		{"for i<n|", false, false},
	} {
		src, off := at(c.src)
		_, cls, ok := tagAt(src, off)
		if ok != c.ok || cls != c.cls {
			t.Errorf("tagAt(%q) = %v %v", c.src, ok, cls)
		}
	}
	for _, c := range []struct {
		src, tag string
		ok       bool
	}{
		{"return <stack |", "stack", true},
		{"return <stack st|", "stack", true},
		{"return <visible |", "visible", true},
		{"return <stack style={{Gap: 8}} |", "stack", true},
		{"return <stack style={{Gap: |", "", false},
		{"return <stack>|", "", false},
		{"return <stack> |", "", false},
		{"if a < b |", "", false},
	} {
		src, off := at(c.src)
		tag, _, ok := attrAt(src, off)
		if ok != c.ok || tag != c.tag {
			t.Errorf("attrAt(%q) = %q %v", c.src, tag, ok)
		}
	}
}

func TestCatalogCompletions(t *testing.T) {
	server := &Server{}
	for _, tt := range []struct {
		src  string
		want []string
		omit string
	}{
		{"return <PaG|", []string{"Pagination"}, ""},
		{"return <pagination |", []string{"total", "onChange", "setCurrent"}, "title"},
		{"return <Accordion><it|", []string{"item"}, ""},
		{`return <Accordion><item title="A > B" |`, []string{"content"}, "style"},
		{`return <Menu><item label="Save" |`, []string{"onClick", "shortcut"}, "content"},
		{`return <Accordion><item title="A"><Text/></item></|`, []string{"Accordion"}, "item"},
		{"return <visible |", []string{"if"}, "style"},
	} {
		t.Run(tt.src, func(t *testing.T) {
			src, off := at(tt.src)
			list, ok := server.completions(&document{text: newText(src)}, off)
			if !ok {
				t.Fatal("no GOX completions")
			}
			labels := map[string]bool{}
			for _, item := range list.Items {
				labels[strings.ToLower(item.Label)] = true
			}
			for _, want := range tt.want {
				if !labels[strings.ToLower(want)] {
					t.Errorf("missing %s in %v", want, labels)
				}
			}
			if labels[strings.ToLower(tt.omit)] {
				t.Errorf("unexpected %s in %v", tt.omit, labels)
			}
		})
	}
}

const view = `package app

import "github.com/xmhrnx/giode/v2"

type counter struct{ count int }

func (c counter) view() giode.Element {
	return <stack style={{Gap: 8}}>
		<text>Count {c.count}</text>
	</stack>
}
`

func TestSourceMap(t *testing.T) {
	out, err := gox.Generate("view.gox", []byte(view), nil)
	if err != nil {
		t.Fatal(err)
	}
	src, gen := newText(view), newText(string(out))
	m := newSourceMap(gen, src, "view.gox")
	for _, word := range []string{"c.count}", "count int", "view()", "giode.Element"} {
		i := strings.Index(view, word)
		g, ok := m.toGen(i)
		if !ok || !strings.HasPrefix(gen.s[g:], strings.TrimSuffix(word, "}")) {
			t.Errorf("toGen(%q) = %d %v: %q", word, g, ok, gen.s[g:min(g+20, len(gen.s))])
			continue
		}
		back, ok := m.toSource(g)
		if !ok || back != i {
			t.Errorf("toSource(toGen(%q)) = %d %v, want %d", word, back, ok, i)
		}
	}
}

// client talks to a Serve in the same process.
type client struct {
	t     *testing.T
	conn  *conn
	resps sync.Map // id → chan *message
	notes chan *message
	next  int
}

func newClient(t *testing.T, opts Options) *client {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(sr, sw, opts) }()
	c := &client{t: t, conn: newConn(cr, cw), notes: make(chan *message, 100)}
	go func() {
		for {
			m, err := c.conn.read()
			if err != nil {
				return
			}
			if m.Method != "" {
				c.notes <- m
				continue
			}
			if ch, ok := c.resps.Load(string(m.ID)); ok {
				ch.(chan *message) <- m
			}
		}
	}()
	t.Cleanup(func() {
		c.call("shutdown", nil)
		c.conn.notify("exit", nil)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the server didn't exit")
		}
	})
	return c
}

func (c *client) call(method string, params any) json.RawMessage {
	c.t.Helper()
	c.next++
	id, _ := json.Marshal(c.next)
	ch := make(chan *message, 1)
	c.resps.Store(string(id), ch)
	p, _ := json.Marshal(params)
	if err := c.conn.write(&message{ID: id, Method: method, Params: p}); err != nil {
		c.t.Fatal(err)
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			c.t.Fatalf("%s: %v", method, m.Error)
		}
		return m.Result
	case <-time.After(60 * time.Second):
		c.t.Fatalf("%s: no answer", method)
	}
	return nil
}

// diagnostics waits for diagnostics of uri that satisfy ok.
func (c *client) diagnostics(uri string, ok func([]diagnostic) bool) []diagnostic {
	c.t.Helper()
	timeout := time.After(60 * time.Second)
	var last []diagnostic
	for {
		select {
		case m := <-c.notes:
			if m.Method != "textDocument/publishDiagnostics" {
				continue
			}
			var p struct {
				URI         string       `json:"uri"`
				Diagnostics []diagnostic `json:"diagnostics"`
			}
			json.Unmarshal(m.Params, &p)
			if p.URI != uri {
				continue
			}
			last = p.Diagnostics
			if ok(last) {
				return last
			}
		case <-timeout:
			c.t.Fatalf("diagnostics of %s: last %+v", uri, last)
		}
	}
}

// project writes a module using a fake Giode to a temporary directory.
func project(t *testing.T) string {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":       "module app\n\ngo 1.22\n\nrequire github.com/xmhrnx/giode/v2 v2.0.0\n\nreplace github.com/xmhrnx/giode/v2 => ./giode\n",
		"giode/go.mod": "module github.com/xmhrnx/giode/v2\n\ngo 1.22\n",
		"giode/giode.go": `package giode

type Element interface{}

type Styles struct {
	Gap   int
	Align string
}

func Box(st Styles, children ...Element) Element   { return nil }
func Stack(st Styles, children ...Element) Element { return nil }
func Text(s string, st ...Styles) Element          { return nil }
`,
		"view.gox": view,
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestServer(t *testing.T) {
	if findGopls() == "" {
		t.Skip("no gopls")
	}
	dir := project(t)
	uri := uriOf(filepath.Join(dir, "view.gox"))
	c := newClient(t, Options{})
	c.call("initialize", map[string]any{
		"processId": nil,
		"rootUri":   uriOf(dir),
		"capabilities": map[string]any{"textDocument": map[string]any{
			"completion": map[string]any{"completionItem": map[string]any{"snippetSupport": true}},
			"hover":      map[string]any{"contentFormat": []string{"markdown"}},
		}},
	})
	c.conn.notify("initialized", map[string]any{})
	src := view
	version := 1
	c.conn.notify("textDocument/didOpen", didOpenParams{TextDocument: textDocumentItem{URI: uri, LanguageID: "gox", Version: 1, Text: src}})
	set := func(s string) {
		src = s
		version++
		c.conn.notify("textDocument/didChange", didChangeParams{
			TextDocument:   versionedTextDocumentIdentifier{URI: uri, Version: version},
			ContentChanges: []contentChange{{Text: s}},
		})
	}
	pos := func(marker string, delta int) position {
		i := strings.Index(src, marker)
		if i < 0 {
			t.Fatalf("no %q", marker)
		}
		return newText(src).position(i + delta)
	}
	params := func(p position) positionParams {
		return positionParams{TextDocument: textDocumentIdentifier{URI: uri}, Position: p}
	}
	none := func(ds []diagnostic) bool { return len(ds) == 0 }
	c.diagnostics(uri, none)

	t.Run("hover on Go", func(t *testing.T) {
		var h hover
		json.Unmarshal(c.call("textDocument/hover", params(pos("c.count}", 3))), &h)
		if !strings.Contains(h.Contents.Value, "count int") {
			t.Errorf("hover: %+v", h)
		}
		if h.Range == nil || h.Range.Start != pos("c.count}", 2) {
			t.Errorf("hover range: %+v", h.Range)
		}
	})
	t.Run("definition", func(t *testing.T) {
		var locs []struct {
			URI   string   `json:"uri"`
			Range lspRange `json:"range"`
		}
		json.Unmarshal(c.call("textDocument/definition", params(pos("c.count}", 3))), &locs)
		if len(locs) != 1 || locs[0].URI != uri || locs[0].Range.Start != pos("count int", 0) {
			t.Errorf("definition: %+v, want %v", locs, pos("count int", 0))
		}
	})
	t.Run("style hover", func(t *testing.T) {
		var h hover
		json.Unmarshal(c.call("textDocument/hover", params(pos("Gap: 8", 1))), &h)
		if !strings.Contains(h.Contents.Value, "**Gap**") {
			t.Errorf("hover: %+v", h)
		}
	})
	t.Run("style completion", func(t *testing.T) {
		set(strings.Replace(view, "{{Gap: 8}}", "{{Gap: 8, Align: \"\"}}", 1))
		c.diagnostics(uri, none)
		var list completionList
		json.Unmarshal(c.call("textDocument/completion", params(pos(`Align: ""`, len(`Align: "`)))), &list)
		var labels []string
		for _, it := range list.Items {
			labels = append(labels, it.Label)
		}
		if !strings.Contains(strings.Join(labels, " "), "center") {
			t.Errorf("completion: %v", labels)
		}
	})
	t.Run("Go completion", func(t *testing.T) {
		set(strings.Replace(view, "{c.count}", "{c.co}", 1))
		c.diagnostics(uri, func(ds []diagnostic) bool { return len(ds) > 0 })
		var list completionList
		json.Unmarshal(c.call("textDocument/completion", params(pos("c.co}", 4))), &list)
		found := false
		for _, it := range list.Items {
			found = found || it.Label == "count"
			if it.Label == "count" && (it.TextEdit == nil || it.TextEdit.Range.Start != pos("c.co}", 2)) {
				t.Errorf("edit: %+v", it.TextEdit)
			}
		}
		if !found {
			t.Errorf("completion: %+v", list.Items)
		}
	})
	t.Run("Go errors", func(t *testing.T) {
		set(strings.Replace(view, "{c.count}", "{c.missing}", 1))
		ds := c.diagnostics(uri, func(ds []diagnostic) bool { return len(ds) > 0 && strings.Contains(ds[0].Message, "missing") })
		if ds[0].Range.Start != pos("c.missing", 2) {
			t.Errorf("diagnostics: %+v", ds)
		}
	})
	t.Run("gox errors", func(t *testing.T) {
		set(strings.Replace(view, "Gap: 8", `Algn: "center"`, 1))
		ds := c.diagnostics(uri, func(ds []diagnostic) bool { return len(ds) > 0 && ds[0].Source == "giode" })
		if !strings.Contains(ds[0].Message, "did you mean Align?") || ds[0].Range.Start != pos("Algn", 0) {
			t.Errorf("diagnostics: %+v", ds)
		}
		// The Go is still generated, without the field, so gopls answers.
		var h hover
		json.Unmarshal(c.call("textDocument/hover", params(pos("c.count}", 3))), &h)
		if !strings.Contains(h.Contents.Value, "count int") {
			t.Errorf("hover with a mistake in a style: %+v", h)
		}
	})
}

func TestSaveKeepsGoInMemory(t *testing.T) {
	dir := project(t)
	uri := uriOf(filepath.Join(dir, "view.gox"))
	c := newClient(t, Options{Gopls: "off"})
	c.call("initialize", map[string]any{"rootUri": uriOf(dir), "initializationOptions": map[string]bool{"generateOnSave": true}})
	c.conn.notify("initialized", map[string]any{})
	c.conn.notify("textDocument/didOpen", didOpenParams{TextDocument: textDocumentItem{URI: uri, LanguageID: "gox", Version: 1, Text: view}})
	c.diagnostics(uri, func(ds []diagnostic) bool { return len(ds) == 0 })
	c.conn.notify("textDocument/didSave", didSaveParams{TextDocument: textDocumentIdentifier{URI: uri}})
	// Wait for the server to process the save before inspecting the directory.
	c.call("shutdown", nil)
	if _, err := os.Stat(filepath.Join(dir, "view_gox.go")); !os.IsNotExist(err) {
		t.Fatalf("unexpected sibling after save: %v", err)
	}
}

func TestDocumentFormatting(t *testing.T) {
	c := newClient(t, Options{Gopls: "off"})
	result := c.call("initialize", map[string]any{})
	var init struct {
		Capabilities struct {
			DocumentFormattingProvider bool `json:"documentFormattingProvider"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(result, &init); err != nil || !init.Capabilities.DocumentFormattingProvider {
		t.Fatalf("formatting capability absent: %s", result)
	}
	uri := uriOf(filepath.Join(t.TempDir(), "view.gox"))
	const src = "package p\nvar title=<Text>{1+2} 🌻</Text>"
	c.conn.notify("textDocument/didOpen", didOpenParams{TextDocument: textDocumentItem{
		URI: uri, LanguageID: "gox", Version: 1, Text: src,
	}})
	params := map[string]any{
		"textDocument": textDocumentIdentifier{URI: uri},
		"options":      map[string]any{"tabSize": 4, "insertSpaces": true},
	}
	var edits []textEdit
	err := json.Unmarshal(c.call("textDocument/formatting", params), &edits)
	if err != nil || len(edits) != 1 {
		t.Fatalf("expected one formatting edit, got %v, %v", edits, err)
	}
	want := "package p\n\nvar title = <Text>{1 + 2} 🌻</Text>\n"
	if edits[0].NewText != want || edits[0].Range.End != (position{Line: 1, Character: 31}) {
		t.Fatalf("got %+v, want formatted GOX and a UTF-16 range", edits[0])
	}
	if _, err := os.Stat(pathOf(uri)); !os.IsNotExist(err) {
		t.Fatalf("editor formatting wrote to disk: %v", err)
	}
}

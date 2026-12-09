package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/scanner"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xmhrnx/giode-cli/internal/gox"
)

// Options configure the server; editors can also set them in the
// initialize request's initializationOptions.
type Options struct {
	// Gopls is the gopls to run for Go in .gox files: "" finds it on
	// PATH, "off" doesn't run one.
	Gopls string `json:"gopls"`
	// GenerateOnSave writes view_gox.go when view.gox is saved without
	// mistakes, so the rest of the package and other tools see it.
	GenerateOnSave *bool `json:"generateOnSave"`
	// Log, when set, gets every message to and from the editor and
	// gopls.
	Log io.Writer `json:"-"`
}

// Server is a language server for .gox files.
type Server struct {
	editor *conn
	opts   Options
	log    *log.Logger

	snippets bool

	gopls *gopls // nil until started, and when there's none

	mu      sync.Mutex
	docs    map[string]*document // by .gox URI
	byGen   map[string]*document // by the generated file's URI
	schemas map[string]*gox.Schema
	onDisk  map[string]*diskMap

	shutdown bool
}

// document is an open .gox file.
type document struct {
	uri, path string
	genURI    string
	text      *text

	// The Go of the last version without mistakes, which gopls has.
	gen        *text
	smap       *sourceMap
	genVersion int
	goplsOpen  bool

	goxDiags   []any // giode generate's mistakes
	fatal      bool  // whether one of them stops the Go being generated
	goplsDiags []any // gopls's, mapped to the .gox file
}

// Serve answers the editor on r and w until it says exit.
func Serve(r io.Reader, w io.Writer, opts Options) error {
	s := &Server{
		editor:  newConn(r, w),
		opts:    opts,
		log:     log.New(os.Stderr, "giode lsp: ", 0),
		docs:    map[string]*document{},
		byGen:   map[string]*document{},
		schemas: map[string]*gox.Schema{},
		onDisk:  map[string]*diskMap{},
	}
	if opts.Log != nil {
		s.editor.trace = tracer(opts.Log, "editor")
	}
	defer s.stopGopls()
	for {
		m, err := s.editor.read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if s.editor.response(m) {
			continue
		}
		if m.Method == "exit" {
			if !s.shutdown {
				return errors.New("exit before shutdown")
			}
			return nil
		}
		if m.isRequest() {
			if m.Method == "initialize" || m.Method == "shutdown" {
				// In order: nothing else may run before or after these.
				res, err := s.request(m)
				s.editor.reply(m.ID, res, err)
				continue
			}
			go func() {
				res, err := s.request(m)
				s.editor.reply(m.ID, res, err)
			}()
			continue
		}
		// Notifications run in order, so a request sees the text before it.
		s.notification(m)
	}
}

func (s *Server) request(m *message) (any, error) {
	switch m.Method {
	case "initialize":
		return s.initialize(m.Params)
	case "shutdown":
		s.shutdown = true
		s.stopGopls()
		return nil, nil
	case "textDocument/completion":
		return s.completion(m.Params)
	case "textDocument/hover":
		return s.hover(m.Params)
	case "textDocument/definition", "textDocument/typeDefinition", "textDocument/implementation",
		"textDocument/references", "textDocument/documentHighlight", "textDocument/signatureHelp":
		return s.forward(m.Method, m.Params)
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "no method " + m.Method}
}

func (s *Server) notification(m *message) {
	var err error
	switch m.Method {
	case "textDocument/didOpen":
		var p didOpenParams
		if err = json.Unmarshal(m.Params, &p); err == nil {
			s.open(p.TextDocument.URI, p.TextDocument.Text)
		}
	case "textDocument/didChange":
		var p didChangeParams
		if err = json.Unmarshal(m.Params, &p); err == nil {
			s.change(p)
		}
	case "textDocument/didSave":
		var p didSaveParams
		if err = json.Unmarshal(m.Params, &p); err == nil {
			s.save(p.TextDocument.URI)
		}
	case "textDocument/didClose":
		var p didCloseParams
		if err = json.Unmarshal(m.Params, &p); err == nil {
			s.close(p.TextDocument.URI)
		}
	case "workspace/didChangeConfiguration":
		var p struct {
			Settings struct {
				Giode *Options `json:"giode"`
			} `json:"settings"`
		}
		if json.Unmarshal(m.Params, &p) == nil && p.Settings.Giode != nil && p.Settings.Giode.GenerateOnSave != nil {
			s.mu.Lock()
			s.opts.GenerateOnSave = p.Settings.Giode.GenerateOnSave
			s.mu.Unlock()
		}
	}
	if err != nil {
		s.log.Printf("%s: %v", m.Method, err)
	}
}

func (s *Server) initialize(params json.RawMessage) (any, error) {
	var p struct {
		Capabilities struct {
			TextDocument struct {
				Completion struct {
					CompletionItem struct {
						SnippetSupport bool `json:"snippetSupport"`
					} `json:"completionItem"`
				} `json:"completion"`
			} `json:"textDocument"`
		} `json:"capabilities"`
		InitializationOptions *Options `json:"initializationOptions"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	s.snippets = p.Capabilities.TextDocument.Completion.CompletionItem.SnippetSupport
	if o := p.InitializationOptions; o != nil {
		if o.Gopls != "" {
			s.opts.Gopls = o.Gopls
		}
		if o.GenerateOnSave != nil {
			s.opts.GenerateOnSave = o.GenerateOnSave
		}
	}
	if s.opts.Gopls != "off" {
		g, err := startGopls(s, params)
		if err != nil {
			s.log.Printf("no Go completion, hover or errors in .gox files: %v", err)
		} else {
			s.gopls = g
		}
	}
	return map[string]any{
		"capabilities": map[string]any{
			"textDocumentSync": map[string]any{
				"openClose": true,
				"change":    2, // incremental
				"save":      map[string]any{"includeText": false},
			},
			"completionProvider": map[string]any{
				"triggerCharacters": []string{"<", "\"", ".", "/"},
			},
			"hoverProvider":             true,
			"definitionProvider":        s.gopls != nil,
			"typeDefinitionProvider":    s.gopls != nil,
			"implementationProvider":    s.gopls != nil,
			"referencesProvider":        s.gopls != nil,
			"documentHighlightProvider": s.gopls != nil,
			"signatureHelpProvider": map[string]any{
				"triggerCharacters": []string{"(", ","},
			},
		},
		"serverInfo": map[string]any{"name": "giode lsp"},
	}, nil
}

func (s *Server) open(uri, src string) {
	path := pathOf(uri)
	d := &document{uri: uri, path: path, text: newText(src)}
	if path != "" {
		d.genURI = uriOf(gox.OutputName(path))
	}
	s.mu.Lock()
	if old := s.docs[uri]; old != nil {
		delete(s.byGen, old.genURI)
	}
	s.docs[uri] = d
	if d.genURI != "" {
		s.byGen[d.genURI] = d
	}
	s.mu.Unlock()
	s.update(d)
}

func (s *Server) change(p didChangeParams) {
	s.mu.Lock()
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		s.mu.Unlock()
		return
	}
	src := d.text.s
	for _, ch := range p.ContentChanges {
		src = applyChange(src, ch)
	}
	d.text = newText(src)
	s.mu.Unlock()
	s.update(d)
}

// update generates the document's Go, passes it to gopls, and publishes
// the diagnostics.
func (s *Server) update(d *document) {
	schema := s.schemaFor(d.path)
	s.mu.Lock()
	src := d.text
	name := d.path
	if name == "" {
		name = "view.gox"
	}
	out, problems, err := gox.Check(name, []byte(src.s), schema)
	if err != nil {
		// gopls keeps the last Go there was.
		d.goxDiags, d.fatal = goxDiagnostics(err, src), true
		s.publishLocked(d)
		s.mu.Unlock()
		return
	}
	d.goxDiags, d.fatal = nil, false
	for _, p := range problems {
		d.goxDiags = append(d.goxDiags, goxDiagnostics(p, src)...)
	}
	d.gen = newText(string(out))
	d.smap = newSourceMap(d.gen, src, filepath.Base(name))
	d.genVersion++
	opened := d.goplsOpen
	d.goplsOpen = true
	version, genURI, genText := d.genVersion, d.genURI, d.gen.s
	s.publishLocked(d)
	s.mu.Unlock()

	if s.gopls == nil || genURI == "" {
		return
	}
	if !opened {
		s.gopls.conn.notify("textDocument/didOpen", didOpenParams{TextDocument: textDocumentItem{
			URI: genURI, LanguageID: "go", Version: version, Text: genText,
		}})
		return
	}
	s.gopls.conn.notify("textDocument/didChange", didChangeParams{
		TextDocument:   versionedTextDocumentIdentifier{URI: genURI, Version: version},
		ContentChanges: []contentChange{{Text: genText}},
	})
}

func (s *Server) save(uri string) {
	s.mu.Lock()
	d := s.docs[uri]
	generate := s.opts.GenerateOnSave == nil || *s.opts.GenerateOnSave
	if d == nil || d.path == "" || d.goxDiags != nil || d.gen == nil || !generate {
		s.mu.Unlock()
		return
	}
	path, out, genURI := d.path, []byte(d.gen.s), d.genURI
	s.mu.Unlock()
	if _, err := gox.Write(path, out); err != nil {
		s.editor.notify("window/showMessage", map[string]any{"type": 1, "message": "giode: " + err.Error()})
		return
	}
	if s.gopls != nil {
		s.gopls.conn.notify("textDocument/didSave", didSaveParams{TextDocument: textDocumentIdentifier{URI: genURI}})
	}
}

func (s *Server) close(uri string) {
	s.mu.Lock()
	d := s.docs[uri]
	if d == nil {
		s.mu.Unlock()
		return
	}
	delete(s.docs, uri)
	delete(s.byGen, d.genURI)
	open := d.goplsOpen
	s.mu.Unlock()
	if s.gopls != nil && open {
		s.gopls.conn.notify("textDocument/didClose", didCloseParams{TextDocument: textDocumentIdentifier{URI: d.genURI}})
	}
	s.editor.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{URI: uri, Diagnostics: []any{}})
}

// publishLocked sends the document's diagnostics: giode generate's, and
// gopls's unless no Go could be generated.
func (s *Server) publishLocked(d *document) {
	diags := append([]any{}, d.goxDiags...)
	if !d.fatal {
		diags = append(diags, d.goplsDiags...)
	}
	s.editor.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{URI: d.uri, Diagnostics: diags})
}

// tracer returns a conn trace that writes to w.
func tracer(w io.Writer, peer string) func(string, []byte) {
	var mu sync.Mutex
	return func(dir string, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, "%s %s %s %s\n", time.Now().Format("15:04:05.000"), peer, dir, b)
	}
}

// goxDiagnostics turns giode generate's error into diagnostics.
func goxDiagnostics(err error, src *text) []any {
	diag := func(line, col int, msg string) any {
		start := src.at(line-1, col-1)
		w, _ := wordAt(src.s, start)
		end := start + max(len(w), 1)
		if l, _ := src.lineCol(start); end > src.lineEnd(l) {
			end = start
		}
		return diagnostic{
			Range:    lspRange{Start: src.position(start), End: src.position(end)},
			Severity: severityError,
			Source:   "giode",
			Message:  msg,
		}
	}
	var ge *gox.Error
	if errors.As(err, &ge) {
		return []any{diag(ge.Line, ge.Col, ge.Msg)}
	}
	var el scanner.ErrorList
	if errors.As(err, &el) {
		var out []any
		for _, e := range el {
			out = append(out, diag(e.Pos.Line, e.Pos.Column, e.Msg))
		}
		return out
	}
	return []any{diag(1, 1, err.Error())}
}

// schemaFor returns the style schema of the Giode used by the module
// the file is in.
func (s *Server) schemaFor(path string) *gox.Schema {
	root := moduleRoot(filepath.Dir(path))
	s.mu.Lock()
	sc := s.schemas[root]
	s.mu.Unlock()
	if sc != nil {
		return sc
	}
	if root == "" {
		sc = gox.LoadSchema(os.TempDir())
	} else {
		sc = gox.LoadSchema(root)
	}
	s.mu.Lock()
	s.schemas[root] = sc
	s.mu.Unlock()
	return sc
}

// moduleRoot returns the directory of the go.mod at or above dir, or "".
func moduleRoot(dir string) string {
	if dir == "" || dir == "." {
		return ""
	}
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}

func (s *Server) doc(uri string) *document {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.docs[uri]
}

func (s *Server) completion(params json.RawMessage) (any, error) {
	var p positionParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	d := s.doc(p.TextDocument.URI)
	if d == nil {
		return nil, nil
	}
	s.mu.Lock()
	off := d.text.offset(p.Position)
	s.mu.Unlock()
	if list, ok := s.completions(d, off); ok {
		return list, nil
	}
	return s.forward("textDocument/completion", params)
}

func (s *Server) hover(params json.RawMessage) (any, error) {
	var p positionParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	d := s.doc(p.TextDocument.URI)
	if d == nil {
		return nil, nil
	}
	s.mu.Lock()
	off := d.text.offset(p.Position)
	s.mu.Unlock()
	if h, ok := s.hoverAt(d, off); ok {
		if h == nil {
			return nil, nil
		}
		return h, nil
	}
	return s.forward("textDocument/hover", params)
}

// forward asks gopls about a position in a .gox file, at the same place
// in the generated Go, and maps its answer back.
func (s *Server) forward(method string, params json.RawMessage) (any, error) {
	if s.gopls == nil {
		return nil, nil
	}
	var p map[string]any
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	td, _ := p["textDocument"].(map[string]any)
	uri, _ := td["uri"].(string)
	d := s.doc(uri)
	if d == nil {
		return nil, nil
	}
	s.mu.Lock()
	if d.smap == nil {
		s.mu.Unlock()
		return nil, nil
	}
	pos, ok := decodePosition(p["position"])
	if !ok {
		s.mu.Unlock()
		return nil, nil
	}
	g, ok := d.smap.toGen(d.text.offset(pos))
	if !ok {
		s.mu.Unlock()
		return nil, nil
	}
	p["position"] = d.gen.position(g)
	p["textDocument"] = map[string]any{"uri": d.genURI}
	s.mu.Unlock()

	raw, err := s.gopls.conn.call(method, p)
	if err != nil {
		var re *rpcError
		if errors.As(err, &re) {
			return nil, &rpcError{Code: codeRequestFailed, Message: re.Message}
		}
		return nil, err
	}
	var res any
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	out, _ := s.mapBack(res, d)
	return out, nil
}

func decodePosition(v any) (position, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return position{}, false
	}
	l, ok1 := m["line"].(float64)
	c, ok2 := m["character"].(float64)
	return position{Line: int(l), Character: int(c)}, ok1 && ok2
}

func decodeRange(v any) (lspRange, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return lspRange{}, false
	}
	a, ok1 := decodePosition(m["start"])
	b, ok2 := decodePosition(m["end"])
	return lspRange{a, b}, ok1 && ok2
}

// mapping is what a generated file's positions map through.
type mapping struct {
	uri  string // of the .gox file
	gen  *text
	smap *sourceMap
}

func (d *document) mapping() *mapping {
	if d.smap == nil {
		return nil
	}
	return &mapping{uri: d.uri, gen: d.gen, smap: d.smap}
}

// mapRange maps a range in generated Go to the .gox file.
func (m *mapping) mapRange(r lspRange) (lspRange, bool) {
	a, ok1 := m.smap.toSource(m.gen.offset(r.Start))
	b, ok2 := m.smap.toSource(m.gen.offset(r.End))
	if !ok1 || !ok2 {
		return lspRange{}, false
	}
	if b < a {
		b = a
	}
	return lspRange{m.smap.src.position(a), m.smap.src.position(b)}, true
}

// mapBack rewrites gopls's answer about the generated Go of d (or of
// other .gox files) to be about the .gox files. Ranges without a URI are
// in d. It reports false for what must be dropped: an edit or location
// in code that comes from no place in a .gox file.
func (s *Server) mapBack(v any, d *document) (any, bool) {
	s.mu.Lock()
	m := d.mapping()
	s.mu.Unlock()
	return s.walk(v, m)
}

func (s *Server) walk(v any, implicit *mapping) (any, bool) {
	switch v := v.(type) {
	case []any:
		out := v[:0]
		for _, e := range v {
			if e, ok := s.walk(e, implicit); ok {
				out = append(out, e)
			}
		}
		return out, true
	case map[string]any:
		uriKey := ""
		for _, k := range []string{"uri", "targetUri"} {
			if _, ok := v[k].(string); ok {
				uriKey = k
			}
		}
		if uriKey != "" {
			uri := v[uriKey].(string)
			m := s.mappingFor(uri)
			if m == nil {
				return v, true // another file
			}
			for _, k := range []string{"range", "targetRange", "targetSelectionRange"} {
				if !s.mapKey(v, k, m) {
					return nil, false
				}
			}
			if _, ok := v["originSelectionRange"]; ok && implicit != nil {
				s.mapKey(v, "originSelectionRange", implicit)
			}
			v[uriKey] = m.uri
			return v, true
		}
		for k, e := range v {
			switch k {
			case "data", "command":
				continue
			case "range", "insert", "replace":
				if implicit == nil || !s.mapKey(v, k, implicit) {
					if k == "range" {
						if _, isEdit := v["newText"]; isEdit {
							return nil, false
						}
						delete(v, k)
						continue
					}
					return nil, false
				}
				continue
			}
			if e2, ok := s.walk(e, implicit); ok {
				v[k] = e2
			} else if _, isList := e.([]any); !isList {
				delete(v, k)
			}
		}
		return v, true
	}
	return v, true
}

// mapKey maps the range under key k, reporting false when it can't.
func (s *Server) mapKey(v map[string]any, k string, m *mapping) bool {
	raw, ok := v[k]
	if !ok {
		return true
	}
	r, ok := decodeRange(raw)
	if !ok {
		return false
	}
	r2, ok := m.mapRange(r)
	if !ok {
		return false
	}
	v[k] = r2
	return true
}

// mappingFor returns the mapping of a generated file's URI: an open
// .gox file's, or one read from the files on disk; nil for other files.
func (s *Server) mappingFor(uri string) *mapping {
	if !strings.HasSuffix(uri, "_gox.go") && !strings.Contains(uri, "_gox_") {
		return nil
	}
	s.mu.Lock()
	d := s.byGen[uri]
	var m *mapping
	if d != nil {
		m = d.mapping()
	}
	s.mu.Unlock()
	if m != nil {
		return m
	}
	return s.diskMapping(uri)
}

// diskMap caches the mapping of a generated file on disk.
type diskMap struct {
	stamp string
	m     *mapping
}

func (s *Server) diskMapping(uri string) *mapping {
	path := pathOf(uri)
	if path == "" {
		return nil
	}
	name, ok := gox.GeneratedFrom(path)
	if !ok {
		return nil
	}
	src := filepath.Join(filepath.Dir(path), name)
	gi, err1 := os.Stat(path)
	si, err2 := os.Stat(src)
	if err1 != nil || err2 != nil {
		return nil
	}
	stamp := fmt.Sprint(gi.ModTime().UnixNano(), gi.Size(), si.ModTime().UnixNano(), si.Size())
	s.mu.Lock()
	c := s.onDisk[path]
	s.mu.Unlock()
	if c != nil && c.stamp == stamp {
		return c.m
	}
	gb, err1 := os.ReadFile(path)
	sb, err2 := os.ReadFile(src)
	if err1 != nil || err2 != nil {
		return nil
	}
	gen, st := newText(string(gb)), newText(string(sb))
	m := &mapping{uri: uriOf(src), gen: gen, smap: newSourceMap(gen, st, name)}
	s.mu.Lock()
	s.onDisk[path] = &diskMap{stamp, m}
	s.mu.Unlock()
	return m
}

// goplsDiagnostics takes gopls's diagnostics for a generated file.
func (s *Server) goplsDiagnostics(params json.RawMessage) {
	var p struct {
		URI         string `json:"uri"`
		Diagnostics []any  `json:"diagnostics"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	d := s.byGen[p.URI]
	var m *mapping
	if d != nil {
		m = d.mapping()
	}
	s.mu.Unlock()
	if d == nil || m == nil {
		return
	}
	out := []any{}
	for _, diag := range p.Diagnostics {
		dm, ok := diag.(map[string]any)
		if !ok || !s.mapKey(dm, "range", m) {
			continue
		}
		if rel, ok := dm["relatedInformation"]; ok {
			rel, _ = s.walk(rel, m)
			dm["relatedInformation"] = rel
		}
		delete(dm, "codeDescription")
		out = append(out, dm)
	}
	s.mu.Lock()
	d.goplsDiags = out
	if !d.fatal {
		s.publishLocked(d)
	}
	s.mu.Unlock()
}

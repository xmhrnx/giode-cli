package lsp

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// The parts of the protocol the server reads or writes itself; what it
// passes between the editor and gopls stays raw JSON.

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start position `json:"start"`
	End   position `json:"end"`
}

type textDocumentIdentifier struct {
	URI string `json:"uri"`
}

type textDocumentItem struct {
	URI        string `json:"uri"`
	LanguageID string `json:"languageId"`
	Version    int    `json:"version"`
	Text       string `json:"text"`
}

type versionedTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
}

type contentChange struct {
	Range *lspRange `json:"range,omitempty"`
	Text  string    `json:"text"`
}

type didOpenParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
}

type didChangeParams struct {
	TextDocument   versionedTextDocumentIdentifier `json:"textDocument"`
	ContentChanges []contentChange                 `json:"contentChanges"`
}

type didCloseParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
}

type didSaveParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
}

type positionParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     position               `json:"position"`
}

type diagnostic struct {
	Range    lspRange `json:"range"`
	Severity int      `json:"severity,omitempty"`
	Source   string   `json:"source,omitempty"`
	Message  string   `json:"message"`
}

type publishDiagnosticsParams struct {
	URI         string `json:"uri"`
	Version     *int   `json:"version,omitempty"`
	Diagnostics []any  `json:"diagnostics"`
}

type markupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type hover struct {
	Contents markupContent `json:"contents"`
	Range    *lspRange     `json:"range,omitempty"`
}

type textEdit struct {
	Range   lspRange `json:"range"`
	NewText string   `json:"newText"`
}

type completionItem struct {
	Label            string         `json:"label"`
	Kind             int            `json:"kind,omitempty"`
	Detail           string         `json:"detail,omitempty"`
	Documentation    *markupContent `json:"documentation,omitempty"`
	SortText         string         `json:"sortText,omitempty"`
	FilterText       string         `json:"filterText,omitempty"`
	InsertTextFormat int            `json:"insertTextFormat,omitempty"`
	TextEdit         *textEdit      `json:"textEdit,omitempty"`
	Command          *command       `json:"command,omitempty"`
}

type command struct {
	Title   string `json:"title"`
	Command string `json:"command"`
}

type completionList struct {
	IsIncomplete bool             `json:"isIncomplete"`
	Items        []completionItem `json:"items"`
}

// Completion item kinds.
const (
	kindProperty  = 10
	kindValue     = 12
	kindKeyword   = 14
	kindSnippet   = 15
	kindEnumValue = 20
	kindClass     = 7
)

const (
	formatPlain   = 1
	formatSnippet = 2
)

// Diagnostic severities.
const severityError = 1

// pathOf returns the file path of a file: URI, or "" for another scheme.
func pathOf(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		// file:///C:/x → C:/x
		p = strings.TrimPrefix(p, "/")
	}
	return filepath.FromSlash(p)
}

// uriOf returns the file: URI of a path.
func uriOf(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// text is a document's content with its line starts, converting LSP
// positions (lines and UTF-16 code units, from 0) to byte offsets.
type text struct {
	s     string
	lines []int // byte offset of each line's start
}

func newText(s string) *text {
	t := &text{s: s, lines: []int{0}}
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			t.lines = append(t.lines, i+1)
		}
	}
	return t
}

// lineEnd returns the offset of line l's end, before its newline.
func (t *text) lineEnd(l int) int {
	if l+1 < len(t.lines) {
		return t.lines[l+1] - 1
	}
	return len(t.s)
}

// offset returns the byte offset of p, clamped to the document.
func (t *text) offset(p position) int {
	if p.Line < 0 {
		return 0
	}
	if p.Line >= len(t.lines) {
		return len(t.s)
	}
	i, end := t.lines[p.Line], t.lineEnd(p.Line)
	for units := 0; i < end && units < p.Character; {
		r, n := utf8.DecodeRuneInString(t.s[i:end])
		units += utf16.RuneLen(r)
		if units < 0 { // an invalid rune
			units += 2
		}
		i += n
	}
	return i
}

// position returns the LSP position of byte offset i.
func (t *text) position(i int) position {
	i = min(max(i, 0), len(t.s))
	l := lineOf(t.lines, i)
	return position{Line: l, Character: utf16Len(t.s[t.lines[l]:i])}
}

// lineCol returns the line and byte column, both from 0, of offset i.
func (t *text) lineCol(i int) (int, int) {
	i = min(max(i, 0), len(t.s))
	l := lineOf(t.lines, i)
	return l, i - t.lines[l]
}

// at returns the offset of line l (from 0) and byte column c, clamped to
// the line.
func (t *text) at(l, c int) int {
	if l < 0 {
		return 0
	}
	if l >= len(t.lines) {
		return len(t.s)
	}
	return min(t.lines[l]+max(c, 0), t.lineEnd(l))
}

func lineOf(lines []int, i int) int {
	lo, hi := 0, len(lines)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if lines[mid] <= i {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// applyChange applies one content change to s.
func applyChange(s string, ch contentChange) string {
	if ch.Range == nil {
		return ch.Text
	}
	t := newText(s)
	a, b := t.offset(ch.Range.Start), t.offset(ch.Range.End)
	if b < a {
		a, b = b, a
	}
	return s[:a] + ch.Text + s[b:]
}

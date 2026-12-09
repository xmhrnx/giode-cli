package lsp

import (
	"encoding/json"

	"github.com/xmhrnx/giode-cli/internal/gox"
)

func (s *Server) formatDocument(params json.RawMessage) ([]textEdit, error) {
	var p struct {
		TextDocument textDocumentIdentifier `json:"textDocument"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	s.mu.Lock()
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		s.mu.Unlock()
		return nil, nil
	}
	path, original := d.path, d.text
	s.mu.Unlock()

	if path == "" {
		path = "view.gox"
	}
	formatted, err := gox.Format(path, []byte(original.s))
	if err != nil {
		return nil, err
	}
	if string(formatted) == original.s {
		return nil, nil
	}
	return []textEdit{{
		Range:   lspRange{End: original.position(len(original.s))},
		NewText: string(formatted),
	}}, nil
}

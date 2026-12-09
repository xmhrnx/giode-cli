package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// gopls is the gopls the server asks about the Go in .gox files. It's
// given the generated Go of each open .gox file as an unsaved file.
type gopls struct {
	conn *conn
	cmd  *exec.Cmd
	done chan struct{}
}

// startGopls starts gopls and initializes it with the editor's own
// initialize parameters, so it sees the same workspace and can answer in
// the forms the editor takes.
func startGopls(s *Server, editorParams json.RawMessage) (*gopls, error) {
	path := s.opts.Gopls
	if path == "" {
		path = findGopls()
		if path == "" {
			return nil, errors.New("gopls isn't on PATH or in $(go env GOPATH)/bin (go install golang.org/x/tools/gopls@latest)")
		}
	}
	cmd := exec.Command(path)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	g := &gopls{conn: newConn(out, in), cmd: cmd, done: make(chan struct{})}
	if s.opts.Log != nil {
		g.conn.trace = tracer(s.opts.Log, "gopls")
	}
	go g.loop(s)

	var p map[string]any
	if err := json.Unmarshal(editorParams, &p); err != nil {
		g.stop()
		return nil, err
	}
	p["processId"] = os.Getpid()
	delete(p, "initializationOptions")
	if caps, ok := p["capabilities"].(map[string]any); ok {
		// Positions are UTF-16, as the server's own.
		if gen, ok := caps["general"].(map[string]any); ok {
			delete(gen, "positionEncodings")
		}
		// The server answers gopls's requests to the client minimally.
		delete(caps, "window")
	}
	type result struct {
		err error
	}
	ch := make(chan result, 1)
	go func() {
		_, err := g.conn.call("initialize", p)
		ch <- result{err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			g.stop()
			return nil, fmt.Errorf("gopls: %v", r.err)
		}
	case <-time.After(30 * time.Second):
		g.stop()
		return nil, errors.New("gopls didn't start in 30s")
	}
	if err := g.conn.notify("initialized", map[string]any{}); err != nil {
		g.stop()
		return nil, err
	}
	return g, nil
}

// findGopls returns the gopls on PATH, or else the one go install put in
// GOPATH's bin, as the Go extensions for editors install it.
func findGopls() string {
	if p, err := exec.LookPath("gopls"); err == nil {
		return p
	}
	out, err := exec.Command("go", "env", "GOBIN", "GOPATH").Output()
	if err != nil {
		return ""
	}
	// One line each, GOBIN's empty when unset.
	lines := strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n")
	var dirs []string
	if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
		dirs = append(dirs, strings.TrimSpace(lines[0]))
	}
	if len(lines) > 1 {
		for _, p := range filepath.SplitList(strings.TrimSpace(lines[1])) {
			dirs = append(dirs, filepath.Join(p, "bin"))
		}
	}
	name := "gopls"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// loop reads what gopls sends until it exits.
func (g *gopls) loop(s *Server) {
	defer close(g.done)
	defer g.conn.close()
	for {
		m, err := g.conn.read()
		if err != nil {
			return
		}
		if g.conn.response(m) {
			continue
		}
		switch {
		case m.Method == "textDocument/publishDiagnostics":
			s.goplsDiagnostics(m.Params)
		case m.Method == "workspace/configuration" && m.isRequest():
			var p struct {
				Items []any `json:"items"`
			}
			json.Unmarshal(m.Params, &p)
			g.conn.reply(m.ID, make([]any, len(p.Items)), nil)
		case m.isRequest():
			// Registrations, progress and the like: accepted, unused.
			g.conn.reply(m.ID, nil, nil)
		}
	}
}

// stop shuts gopls down.
func (g *gopls) stop() {
	select {
	case <-g.done:
		return
	default:
	}
	go func() {
		g.conn.call("shutdown", nil)
		g.conn.notify("exit", nil)
	}()
	select {
	case <-g.done:
	case <-time.After(3 * time.Second):
		g.cmd.Process.Kill()
		<-g.done
	}
	g.cmd.Wait()
}

func (s *Server) stopGopls() {
	if s.gopls != nil {
		s.gopls.stop()
	}
}

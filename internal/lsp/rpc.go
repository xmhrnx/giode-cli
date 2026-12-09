// Package lsp is the language server for .gox files, run by giode lsp.
//
// It answers for the parts of a .gox file that are Giode's (tags,
// attributes, style={{...}}) from the style schema of the project's
// Giode version, reports the mistakes giode generate would, and passes
// everything about the Go in between to gopls, through the Go generated
// from the file and its line directives.
package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
)

// message is a JSON-RPC 2.0 request, notification or response.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// JSON-RPC and LSP error codes.
const (
	codeMethodNotFound = -32601
	codeInternal       = -32603
	codeRequestFailed  = -32803
)

// isRequest reports whether m expects a response.
func (m *message) isRequest() bool { return m.Method != "" && len(m.ID) > 0 }

// conn is one end of a JSON-RPC connection over LSP's framing
// (Content-Length headers).
type conn struct {
	r *bufio.Reader

	// trace, when set, gets each message read ("<-") and written ("->").
	trace func(dir string, b []byte)

	wmu sync.Mutex
	w   io.Writer

	mu      sync.Mutex
	nextID  int
	pending map[string]chan *message
	closed  bool
}

func newConn(r io.Reader, w io.Writer) *conn {
	return &conn{r: bufio.NewReader(r), w: w, pending: map[string]chan *message{}}
}

// read returns the next message.
func (c *conn) read() (*message, error) {
	tp := textproto.NewReader(c.r)
	h, err := tp.ReadMIMEHeader()
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Content-Length")))
	if err != nil || n < 0 {
		return nil, fmt.Errorf("lsp: bad Content-Length %q", h.Get("Content-Length"))
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(c.r, b); err != nil {
		return nil, err
	}
	if c.trace != nil {
		c.trace("<-", b)
	}
	var m message
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("lsp: %v", err)
	}
	return &m, nil
}

// write sends m.
func (c *conn) write(m *message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.trace != nil {
		c.trace("->", b)
	}
	if _, err := fmt.Fprintf(c.w, "Content-Length: %d\r\n\r\n", len(b)); err != nil {
		return err
	}
	_, err = c.w.Write(b)
	return err
}

// notify sends a notification.
func (c *conn) notify(method string, params any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(&message{Method: method, Params: p})
}

// reply answers the request with the given ID.
func (c *conn) reply(id json.RawMessage, result any, err error) error {
	m := &message{ID: id}
	if err != nil {
		e, ok := err.(*rpcError)
		if !ok {
			e = &rpcError{Code: codeInternal, Message: err.Error()}
		}
		m.Error = e
	} else {
		r, merr := json.Marshal(result)
		if merr != nil {
			return merr
		}
		m.Result = r
	}
	return c.write(m)
}

// call sends a request and waits for its response, which dispatch hands
// over. The result is raw JSON ("null" included).
func (c *conn) call(method string, params any) (json.RawMessage, error) {
	p, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, io.ErrClosedPipe
	}
	c.nextID++
	id := strconv.Itoa(c.nextID)
	ch := make(chan *message, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.write(&message{ID: json.RawMessage(id), Method: method, Params: p}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	res, ok := <-ch
	if !ok {
		return nil, io.ErrClosedPipe
	}
	if res.Error != nil {
		return nil, res.Error
	}
	if len(res.Result) == 0 {
		return json.RawMessage("null"), nil
	}
	return res.Result, nil
}

// response hands a response to the call waiting for it, reporting
// whether one was.
func (c *conn) response(m *message) bool {
	if m.Method != "" || len(m.ID) == 0 {
		return false
	}
	c.mu.Lock()
	ch, ok := c.pending[string(m.ID)]
	delete(c.pending, string(m.ID))
	c.mu.Unlock()
	if ok {
		ch <- m
	}
	return ok
}

// close fails the calls still waiting.
func (c *conn) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

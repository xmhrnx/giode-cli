// Package toolinstall downloads and unpacks the toolchains giode doctor
// install sets up: the Android SDK's command-line tools and a JDK.
package toolinstall

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Download fetches url into path, checking it against sum - "sha1:<hex>"
// or "sha256:<hex>" - through a temporary file, so a failed download
// leaves nothing behind. It reports progress to w, if not nil.
func Download(url, path, sum string, w io.Writer) error {
	algo, want, ok := strings.Cut(sum, ":")
	var h hash.Hash
	switch {
	case !ok || want == "":
		return fmt.Errorf("download %s: no checksum", url)
	case algo == "sha1":
		h = sha1.New()
	case algo == "sha256":
		h = sha256.New()
	default:
		return fmt.Errorf("download %s: unknown checksum %q", url, algo)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	dst := io.MultiWriter(tmp, h)
	if w != nil {
		p := &meter{w: w, total: resp.ContentLength, name: strings.TrimPrefix(filepath.Base(path), ".")}
		defer p.done()
		dst = io.MultiWriter(dst, p)
	}
	if _, err := io.Copy(dst, resp.Body); err != nil {
		tmp.Close()
		return fmt.Errorf("download %s: %w", url, err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, want) {
		return fmt.Errorf("download %s: %s checksum %s, want %s", url, algo, got, want)
	}
	return os.Rename(tmp.Name(), path)
}

// meter prints a download's progress at most every half second.
type meter struct {
	w     io.Writer
	name  string
	total int64
	n     int64
	last  time.Time
}

func (m *meter) Write(p []byte) (int, error) {
	m.n += int64(len(p))
	if time.Since(m.last) >= 500*time.Millisecond {
		m.last = time.Now()
		m.print()
	}
	return len(p), nil
}

func (m *meter) print() {
	if m.total > 0 {
		fmt.Fprintf(m.w, "\r  downloading %s: %d%% of %s ", m.name, m.n*100/m.total, mb(m.total))
	} else {
		fmt.Fprintf(m.w, "\r  downloading %s: %s ", m.name, mb(m.n))
	}
}

func (m *meter) done() {
	m.print()
	fmt.Fprintln(m.w)
}

func mb(n int64) string {
	return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
}

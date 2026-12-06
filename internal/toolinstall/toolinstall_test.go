package toolinstall

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type entry struct {
	name, body, link string
	dir              bool
	mode             os.FileMode
}

func writeZip(t *testing.T, path string, entries []entry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		switch {
		case e.dir:
			h.SetMode(os.ModeDir | 0o755)
		case e.link != "":
			h.SetMode(os.ModeSymlink | 0o777)
		default:
			h.SetMode(e.mode | 0o644)
		}
		fw, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if e.link != "" {
			fw.Write([]byte(e.link))
		} else {
			fw.Write([]byte(e.body))
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func writeTar(t *testing.T, path string, entries []entry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	w := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: int64(e.mode | 0o644), Typeflag: tar.TypeReg, Size: int64(len(e.body))}
		switch {
		case e.dir:
			h.Typeflag, h.Mode, h.Size = tar.TypeDir, 0o755, 0
		case e.link != "":
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.link, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e.body))
	}
	w.Close()
	gz.Close()
	f.Close()
}

func TestExtract(t *testing.T) {
	for _, kind := range []string{".zip", ".tar.gz"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			archive := filepath.Join(dir, "a"+kind)
			entries := []entry{
				{name: "jdk-17/", dir: true},
				{name: "jdk-17/bin/java", body: "#!/bin/sh\n", mode: 0o755},
				{name: "jdk-17/release", body: `JAVA_VERSION="17.0.9"`},
			}
			if runtime.GOOS != "windows" {
				entries = append(entries, entry{name: "jdk-17/lib/current", link: "../bin"})
			}
			if kind == ".zip" {
				writeZip(t, archive, entries)
			} else {
				writeTar(t, archive, entries)
			}
			out := filepath.Join(dir, "out")
			if err := Extract(archive, out, 1); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(out, "release"))
			if err != nil || !strings.Contains(string(b), "17.0.9") {
				t.Fatalf("release: %q, %v", b, err)
			}
			fi, err := os.Stat(filepath.Join(out, "bin", "java"))
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				if fi.Mode()&0o100 == 0 {
					t.Errorf("bin/java mode %v, want executable", fi.Mode())
				}
				if target, err := os.Readlink(filepath.Join(out, "lib", "current")); err != nil || target != "../bin" {
					t.Errorf("lib/current links to %q, %v", target, err)
				}
			}
		})
	}
}

// Entries are kept inside the destination: ".." is clamped, links out
// of it and entries under links are refused. Everything happens in
// temporary folders.
func TestExtractStaysInside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	cases := []struct {
		name    string
		entries []entry
		refused bool
	}{
		{"dotdot", []entry{{name: "top/../../outside.txt", body: "x"}}, false},
		{"absolute link", []entry{{name: "top/l", link: "/tmp"}}, true},
		{"link up", []entry{{name: "top/l", link: "../.."}}, true},
		{"under a link", []entry{{name: "top/l", link: "."}, {name: "top/l/x.txt", body: "x"}}, true},
	}
	for _, kind := range []string{".zip", ".tar.gz"} {
		for _, c := range cases {
			t.Run(kind+"/"+c.name, func(t *testing.T) {
				root := t.TempDir()
				archive := filepath.Join(root, "a"+kind)
				if kind == ".zip" {
					writeZip(t, archive, c.entries)
				} else {
					writeTar(t, archive, c.entries)
				}
				out := filepath.Join(root, "deep", "out")
				err := Extract(archive, out, 1)
				if c.refused && !errors.Is(err, errUnsafe) {
					t.Errorf("Extract = %v, want it refused", err)
				}
				if !c.refused && err != nil {
					t.Errorf("Extract = %v", err)
				}
				for _, p := range []string{filepath.Join(root, "outside.txt"), filepath.Join(root, "deep", "outside.txt"), filepath.Join(root, "deep", "x.txt")} {
					if _, err := os.Stat(p); err == nil {
						t.Errorf("%s was written outside the destination", p)
					}
				}
			})
		}
	}
}

func TestDownload(t *testing.T) {
	body := "archive contents"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
	defer srv.Close()
	sum := sha256.Sum256([]byte(body))
	dir := t.TempDir()
	p := filepath.Join(dir, "a.zip")
	if err := Download(srv.URL, p, "sha256:"+hex.EncodeToString(sum[:]), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != body {
		t.Errorf("downloaded %q", b)
	}
	bad := filepath.Join(dir, "b.zip")
	if err := Download(srv.URL, bad, "sha256:00", nil); err == nil {
		t.Error("a wrong checksum was accepted")
	}
	if _, err := os.Stat(bad); err == nil {
		t.Error("a download with a wrong checksum was kept")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.part")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

const repoXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<sdk:sdk-repository xmlns:sdk="http://schemas.android.com/sdk/android/repo/repository2/03" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <channel id="channel-0">stable</channel>
  <channel id="channel-3">canary</channel>
  <remotePackage path="cmdline-tools;latest">
    <revision><major>25</major><minor>0</minor></revision>
    <channelRef ref="channel-3"/>
    <archives>
      <archive><complete><checksum type="sha1">ccc</checksum><url>commandlinetools-linux-2_latest.zip</url></complete><host-os>linux</host-os></archive>
    </archives>
  </remotePackage>
  <remotePackage path="cmdline-tools;latest">
    <revision><major>24</major><minor>0</minor></revision>
    <channelRef ref="channel-0"/>
    <archives>
      <archive><complete><checksum type="sha1">aaa</checksum><url>commandlinetools-linux-1_latest.zip</url></complete><host-os>linux</host-os></archive>
      <archive><complete><checksum type="sha1">bbb</checksum><url>commandlinetools-mac_x86_64-1_latest.zip</url></complete><host-os>macosx</host-os><host-arch>x64</host-arch></archive>
      <archive><complete><checksum type="sha1">ddd</checksum><url>commandlinetools-mac_arm64-1_latest.zip</url></complete><host-os>macosx</host-os><host-arch>aarch64</host-arch></archive>
    </archives>
  </remotePackage>
</sdk:sdk-repository>`

func TestCmdlineTools(t *testing.T) {
	for _, c := range []struct{ goos, goarch, url, sum string }{
		{"linux", "amd64", "commandlinetools-linux-1_latest.zip", "sha1:aaa"},
		{"darwin", "arm64", "commandlinetools-mac_arm64-1_latest.zip", "sha1:ddd"},
		{"darwin", "amd64", "commandlinetools-mac_x86_64-1_latest.zip", "sha1:bbb"},
	} {
		a, err := cmdlineTools(strings.NewReader(repoXML), c.goos, c.goarch)
		if err != nil {
			t.Fatalf("%s/%s: %v", c.goos, c.goarch, err)
		}
		if a.URL != "https://dl.google.com/android/repository/"+c.url || a.Sum != c.sum || a.Version != "24.0" {
			t.Errorf("%s/%s: %+v", c.goos, c.goarch, a)
		}
	}
	if _, err := cmdlineTools(strings.NewReader(repoXML), "windows", "amd64"); err == nil {
		t.Error("an archive was found for Windows, which the repository doesn't list")
	}
}

func TestJDKAsset(t *testing.T) {
	a, err := jdkAsset(strings.NewReader(`[{"binary":{"package":{"link":"https://example.com/jdk.tar.gz","checksum":"abc","name":"jdk.tar.gz"}},"release_name":"jdk-17.0.9+9"}]`))
	if err != nil {
		t.Fatal(err)
	}
	if a.URL != "https://example.com/jdk.tar.gz" || a.Sum != "sha256:abc" || a.Version != "jdk-17.0.9+9" {
		t.Errorf("%+v", a)
	}
}

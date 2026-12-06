package toolinstall

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Extract unpacks a .zip, .tar.gz or .tgz archive into dir, dropping
// the first strip elements of each entry's path ("jdk-17.0.9+9/bin/java"
// with strip 1 lands in dir/bin/java). Entries that would land outside
// dir, symbolic links pointing out of it and entries under symbolic
// links are refused.
func Extract(archive, dir string, strip int) error {
	x := &extractor{dir: dir, strip: strip, checked: map[string]bool{}}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var err error
	if strings.HasSuffix(archive, ".zip") {
		err = x.unzip(archive)
	} else {
		err = x.untar(archive)
	}
	if err != nil {
		return fmt.Errorf("unpack %s: %w", filepath.Base(archive), err)
	}
	return nil
}

// errUnsafe is an archive entry that would land outside the folder it's
// unpacked into.
var errUnsafe = errors.New("archive entry outside the destination")

type extractor struct {
	dir   string
	strip int
	// checked holds the folders already known not to be symbolic
	// links.
	checked map[string]bool
}

// target returns where an entry goes, relative to x.dir, or "" for an
// entry the strip removes entirely.
func (x *extractor) target(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	parts := strings.Split(strings.Trim(path.Clean("/"+name), "/"), "/")
	if len(parts) <= x.strip || parts[0] == "" {
		return "", nil
	}
	rel := filepath.FromSlash(path.Join(parts[x.strip:]...))
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%w: %s", errUnsafe, name)
	}
	return rel, nil
}

// prepare makes rel's parent folders, refusing to create anything under
// a symbolic link - one pointing back up could carry later entries out
// of x.dir.
func (x *extractor) prepare(rel string) (string, error) {
	parent := filepath.Dir(rel)
	if parent != "." {
		var sofar string
		for _, p := range strings.Split(parent, string(filepath.Separator)) {
			sofar = filepath.Join(sofar, p)
			if x.checked[sofar] {
				continue
			}
			fi, err := os.Lstat(filepath.Join(x.dir, sofar))
			switch {
			case os.IsNotExist(err):
				if err := os.Mkdir(filepath.Join(x.dir, sofar), 0o755); err != nil {
					return "", err
				}
			case err != nil:
				return "", err
			case fi.Mode()&fs.ModeSymlink != 0:
				return "", fmt.Errorf("%w: %s is under a symbolic link", errUnsafe, rel)
			case !fi.IsDir():
				return "", fmt.Errorf("%s: %s isn't a folder", rel, sofar)
			}
			x.checked[sofar] = true
		}
	}
	dst := filepath.Join(x.dir, rel)
	if fi, err := os.Lstat(dst); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		// Replace a link rather than write through it.
		if err := os.Remove(dst); err != nil {
			return "", err
		}
	}
	return dst, nil
}

func (x *extractor) dirEntry(rel string) error {
	if _, err := x.prepare(filepath.Join(rel, "x")); err != nil {
		return err
	}
	return nil
}

func (x *extractor) file(rel string, mode fs.FileMode, r io.Reader) error {
	dst, err := x.prepare(rel)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (x *extractor) symlink(rel, target string) error {
	if filepath.IsAbs(target) || strings.HasPrefix(target, "/") || !filepath.IsLocal(filepath.Join(filepath.Dir(rel), filepath.FromSlash(target))) {
		return fmt.Errorf("%w: %s links to %s", errUnsafe, rel, target)
	}
	dst, err := x.prepare(rel)
	if err != nil {
		return err
	}
	os.Remove(dst)
	return os.Symlink(target, dst)
}

func (x *extractor) unzip(archive string) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		rel, err := x.target(f.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			err = x.dirEntry(rel)
		case mode&fs.ModeSymlink != 0:
			var b []byte
			if b, err = readEntry(f); err == nil {
				err = x.symlink(rel, string(b))
			}
		default:
			var rc io.ReadCloser
			if rc, err = f.Open(); err == nil {
				err = x.file(rel, mode|0o644, rc)
				rc.Close()
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 4096))
}

func (x *extractor) untar(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := x.target(h.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = x.dirEntry(rel)
		case tar.TypeReg:
			err = x.file(rel, h.FileInfo().Mode()|0o644, tr)
		case tar.TypeSymlink:
			err = x.symlink(rel, h.Linkname)
		default:
			// Hard links, devices and the like: JDKs and the SDK
			// tools have none that matter.
		}
		if err != nil {
			return err
		}
	}
}

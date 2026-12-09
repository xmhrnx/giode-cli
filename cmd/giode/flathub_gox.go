package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/xmhrnx/giode-cli/internal/gox"
)

// The source module in the manifest builds with the SDK's Go compiler and
// its one pinned dependency. Its binary runs from the app directory so Go
// resolves component imports and the style schema against the tagged app.
const offlineMain = `package main

import (
	"fmt"
	"log"
	"os"

	"offline/compiler"
)

func main() {
	root, work := os.Args[1], os.Args[2]
	overlay, err := gox.Overlay(root, work, gox.LoadSchema(root))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(overlay)
}
`

func taggedGOX(moduleDir, commit string) (bool, error) {
	files, err := gitOutput(moduleDir, "ls-tree", "-r", "-z", "--name-only", commit, "--", ".")
	if err != nil {
		return false, err
	}
	for name := range strings.SplitSeq(files, "\x00") {
		if filepath.Ext(name) == gox.Ext {
			return true, nil
		}
	}
	return false, nil
}

func flathubGOXSources(dir, cache string) ([]flatpakSource, error) {
	version := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, m := range info.Deps {
			if m.Path == "golang.org/x/mod" {
				version = m.Version
				break
			}
		}
	}
	if version == "" {
		return nil, fmt.Errorf("could not identify the GOX compiler's x/mod version")
	}
	rel := "golang.org/x/mod/@v/" + version + ".zip"
	sum, err := moduleFileSHA(filepath.Join(cache, "cache", "download", filepath.FromSlash(rel)), goProxy+"/"+rel)
	if err != nil {
		return nil, err
	}
	archiveDepth := 3
	const dest = ".giode-flathub"
	out := []flatpakSource{
		{Type: "archive", URL: goProxy + "/" + rel, SHA256: sum, Dest: dest + "/xmod", StripComponents: &archiveDepth},
		{Type: "inline", Dest: dest, DestFilename: "go.mod", Contents: "module offline\n\ngo 1.25.0\n\nrequire golang.org/x/mod " + version + "\nreplace golang.org/x/mod => ./xmod\n"},
		{Type: "inline", Dest: dest, DestFilename: "main.go", Contents: offlineMain},
	}
	entries, err := gox.Sources.ReadDir(".")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "gox-compiler"), 0o755); err != nil {
		return nil, err
	}
	for _, f := range entries {
		body, err := gox.Sources.ReadFile(f.Name())
		if err != nil {
			return nil, err
		}
		path := filepath.Join("gox-compiler", f.Name())
		if err := os.WriteFile(filepath.Join(dir, path), body, 0o644); err != nil {
			return nil, err
		}
		out = append(out, flatpakSource{Type: "file", Path: filepath.ToSlash(path), Dest: dest + "/compiler"})
	}
	return out, nil
}

const offlineGOXBuild = `work=$(mktemp -d); (cd "$root/.giode-flathub" && GOWORK=off go build -o "$work/gox" .); overlay=$("$work/gox" "$(dirname "$(go env GOMOD)")" "$work"); if [ -n "$overlay" ]; then export GOFLAGS="$GOFLAGS -overlay=$overlay"; fi; `

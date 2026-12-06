package main

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmhrnx/giode-cli/internal/config"
)

// The setup's window is generated as a package of the project, which
// builds for Windows with the project's giode. GIODE_SRC points at a
// giode checkout with system/setup (../giode by default).
func TestSetupUIBuilds(t *testing.T) {
	src := os.Getenv("GIODE_SRC")
	if src == "" {
		src, _ = filepath.Abs("../../../giode")
	}
	if _, err := os.Stat(filepath.Join(src, "system", "setup", "setup.go")); err != nil {
		t.Skip("no giode checkout with system/setup; set GIODE_SRC")
	}
	dir := t.TempDir()
	write := func(name, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644)
	}
	gomod, _ := os.ReadFile(filepath.Join(src, "go.mod"))
	goLine, module := "go 1.24", giodeModule
	for l := range strings.SplitSeq(string(gomod), "\n") {
		if strings.HasPrefix(l, "go ") {
			goLine = l
		}
		if m, ok := strings.CutPrefix(l, "module "); ok {
			module = strings.TrimSpace(m)
		}
	}
	version := "v0.0.0"
	if module == giodeModule {
		version = "v2.0.0"
	}
	write("go.mod", "module example.com/notes\n\n"+goLine+"\n\nrequire "+module+" "+version+"\n\nreplace "+module+" => "+src+"\n")
	gosum, _ := os.ReadFile(filepath.Join(src, "go.sum"))
	write("go.sum", string(gosum))
	write("installer/ui.go", "package installer\n\nimport \""+module+"/system/setup\"\n\nfunc Run(i *setup.Installer) error { return setup.DefaultUI(i) }\n")
	f, _ := os.Create(filepath.Join(dir, "bg.png"))
	png.Encode(f, image.NewNRGBA(image.Rect(0, 0, 64, 40)))
	f.Close()
	write("LICENSE.txt", "Be nice.\r\n")
	write("Notes.exe", "MZ")

	c := &config.Config{Dir: dir}
	c.App.Name, c.App.ID, c.App.Version = "Notes", "com.example.notes", "2.0.0"
	c.Windows.Installer.License = "LICENSE.txt"
	c.Windows.Installer.UI = &config.InstallerUI{BackgroundImage: "bg.png", Accent: "#7c3aed", Button: config.InstallerButton{Gradient: []string{"#7c3aed", "#db2777"}}}
	c.Windows.Installer.Options = []config.InstallerOption{{ID: "login", Label: "Start at login", Default: true}}
	for _, own := range []bool{false, true} {
		if own {
			c.Windows.Installer.UIPackage = "./installer"
		}
		opts := installerOptions(c, filepath.Join(dir, "Notes.exe"), "")
		gen := filepath.Join(dir, setupUIDir)
		if err := writeSetupUI(c, gen, opts, filepath.Join(dir, "Notes.exe")); err != nil {
			t.Fatal(err)
		}
		var info setupInfo
		b, _ := os.ReadFile(filepath.Join(gen, "payload", "setup.json"))
		if err := json.Unmarshal(b, &info); err != nil {
			t.Fatal(err)
		}
		if info.Style.BackgroundImage != "background.png" || info.License != "Be nice.\n" || info.Order[1] != "license" || len(info.Options) != 1 {
			t.Errorf("setup.json: %+v", info)
		}
		for _, name := range []string{"setup.exe", "background.png"} {
			if _, err := os.Stat(filepath.Join(gen, "payload", name)); err != nil {
				t.Errorf("payload lacks %s", name)
			}
		}
		cmd := exec.Command("go", "build", "-o", filepath.Join(dir, "setup-ui.exe"), "./"+setupUIDir)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "GOFLAGS=-mod=mod")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("own package %v: building the setup's window for Windows: %v\n%s", own, err, out)
		}
		cleanSetupUI(c)
	}
}

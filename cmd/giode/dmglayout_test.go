package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmhrnx/giode-cli/internal/config"
)

func TestDMGLayout(t *testing.T) {
	dir := t.TempDir()
	bg := filepath.Join(dir, "dmg.png")
	f, _ := os.Create(bg)
	png.Encode(f, image.NewNRGBA(image.Rect(0, 0, 660, 420)))
	f.Close()
	c := &config.Config{Dir: dir}
	c.App.Name = `My "Notes"`
	c.MacOS.DMG = config.MacOSDMG{
		Background:  "dmg.png",
		AppPosition: []int{170, 200},
		Files:       []config.DMGFile{{Path: "docs/README.pdf", Position: []int{330, 360}}},
	}
	if !c.MacOS.DMG.Styled() {
		t.Fatal("a background doesn't lay the window out")
	}
	l, err := resolveDMGLayout(c, "/build/My Notes.app")
	if err != nil {
		t.Fatal(err)
	}
	if l.Window != image.Pt(660, 420) || l.AppAt != image.Pt(170, 200) || l.ApplicationsAt != image.Pt(495, 210) || l.IconSize != 128 || l.Background != "background.png" || !l.Links {
		t.Errorf("layout: %+v", l)
	}
	s := layoutScript(l)
	for _, want := range []string{
		`tell disk "My \"Notes\""`,
		`set the bounds of container window to {200, 120, 860, 568}`,
		`set background picture of opts to file ".background:background.png"`,
		`set position of item "My Notes.app" of container window to {170, 200}`,
		`set position of item "Applications" of container window to {495, 210}`,
		`set position of item "README.pdf" of container window to {330, 360}`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %s:\n%s", want, s)
		}
	}

	// Without the link, nothing places it; a Retina background is one TIFF.
	c.MacOS.DMG.NoApplicationsLink = true
	c.MacOS.DMG.Background2x = "dmg@2x.png"
	l, _ = resolveDMGLayout(c, "/build/My Notes.app")
	if s := layoutScript(l); strings.Contains(s, `"Applications"`) || l.Background != "background.tiff" {
		t.Errorf("no link, Retina background: %s\n%s", l.Background, s)
	}
	if (config.MacOSDMG{}).Styled() {
		t.Error("an empty macos.dmg lays the window out")
	}
}

func TestDMGValidate(t *testing.T) {
	c := &config.Config{}
	c.MacOS.DMG = config.MacOSDMG{Background2x: "x@2x.png", AppPosition: []int{1}, Files: []config.DMGFile{{}}}
	errs := c.Validate()
	got := ""
	if errs != nil {
		got = errs.Error()
	}
	for _, want := range []string{"background_2x needs", "app_position must be", "file[0]: path is required"} {
		if !strings.Contains(got, want) {
			t.Errorf("validation lacks %s:\n%s", want, got)
		}
	}
}

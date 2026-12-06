package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/xmhrnx/giode-cli/internal/config"
	"github.com/xmhrnx/giode-cli/internal/installer"
)

// The setup program's own window: a Giode app (giode's system/setup
// package) in front of the NSIS setup, which it embeds and runs
// silently with the user's choices. giode writes it as a package of the
// project - so it builds with the project's giode - in .giode/setup-ui:
// main.go and the payload it embeds, setup.json (what giode.toml says)
// and the pictures, with setup.exe when building.

// setupUIDir is where the setup's window is generated, relative to the
// project.
const setupUIDir = ".giode/setup-ui"

// usesSetupUI reports whether the setup program has a window of the
// app's own.
func usesSetupUI(c *config.Config) bool {
	return c.Windows.Installer.UI != nil || c.Windows.Installer.UIPackage != ""
}

// setupInfo is giode's setup.Info, written as setup.json.
type setupInfo struct {
	Name, ID, Version, Publisher, Website string
	Exe                                   string
	PerMachine                            bool
	SizeKB                                int64
	License                               string
	StartMenu, Desktop, ChooseShortcuts   bool
	RunAfterInstall                       bool
	Options                               []setupOption
	Pages                                 []setupPage
	Order                                 []string
	WelcomeTitle, WelcomeText             string
	FinishTitle, FinishText               string
	Style                                 setupStyle
}

type setupOption struct {
	ID, Label string
	Default   bool
}

type setupPage struct {
	ID, Title, Subtitle, Text, Image string
}

type setupStyle struct {
	Width, Height           int
	Background              string
	BackgroundGradient      []string
	BackgroundImage         string
	Logo                    string
	LogoHeight              int
	Text, Muted, Accent     string
	Panel                   string
	PanelRadius             int
	FontFamily              string
	Radius                  int
	Button, SecondaryButton setupButton
	Dark                    bool
}

type setupButton struct {
	Background, Color, HoverBackground, BorderColor string
	BorderWidth, Radius, Height                     int
	Gradient                                        []string
	Bold                                            bool
}

func toSetupButton(b config.InstallerButton) setupButton {
	return setupButton{Background: b.Background, Color: b.Color, HoverBackground: b.HoverBackground, BorderColor: b.BorderColor,
		BorderWidth: b.BorderWidth, Radius: b.Radius, Height: b.Height, Gradient: b.Gradient, Bold: b.Bold}
}

// writeSetupUI generates the setup's window package in dir: main.go and
// payload/ with setup.json and the pictures; nsis, when set, is the
// NSIS setup it embeds. o are the setup's options, as the NSIS setup
// was built with.
func writeSetupUI(c *config.Config, dir string, o installer.Options, nsis string) error {
	payload := filepath.Join(dir, "payload")
	if err := os.MkdirAll(payload, 0o755); err != nil {
		return err
	}
	inst := c.Windows.Installer
	info := setupInfo{
		Name: o.Name, ID: o.ID, Version: o.Version, Publisher: o.Publisher, Website: o.Website,
		Exe: filepath.Base(o.Exe), PerMachine: o.PerMachine,
		StartMenu: o.StartMenu, Desktop: o.DesktopShortcut, ChooseShortcuts: o.ChooseShortcuts,
		RunAfterInstall: o.RunAfterInstall,
		WelcomeTitle:    o.WelcomeTitle, WelcomeText: o.WelcomeText, FinishTitle: o.FinishTitle, FinishText: o.FinishText,
		Order: o.Pages,
	}
	if len(info.Order) == 0 {
		info.Order = installer.DefaultPages(o)
	}
	for _, f := range append([]string{o.Exe}, o.Files...) {
		if st, err := os.Stat(f); err == nil {
			info.SizeKB += (st.Size() + 1023) / 1024
		}
	}
	if o.License != "" {
		b, err := os.ReadFile(o.License)
		if err != nil {
			return fmt.Errorf("windows.installer.license: %w", err)
		}
		info.License = strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	for _, ch := range o.Choices {
		info.Options = append(info.Options, setupOption{ID: ch.ID, Label: ch.Label, Default: ch.Default})
	}
	// Pictures go into the payload under names of their own.
	picture := func(src, name string) (string, error) {
		if src == "" {
			return "", nil
		}
		name += strings.ToLower(filepath.Ext(src))
		if err := copyFile(c.Path(src), filepath.Join(payload, name)); err != nil {
			return "", err
		}
		return name, nil
	}
	for n, p := range inst.CustomPages {
		img, err := picture(p.Image, fmt.Sprintf("page%d", n))
		if err != nil {
			return fmt.Errorf("windows.installer.page %s: %w", p.ID, err)
		}
		info.Pages = append(info.Pages, setupPage{ID: p.ID, Title: p.Title, Subtitle: p.Subtitle, Text: p.Text, Image: img})
	}
	if ui := inst.UI; ui != nil {
		info.Style = setupStyle{
			Width: ui.Width, Height: ui.Height, Background: ui.Background, BackgroundGradient: ui.BackgroundGradient,
			LogoHeight: ui.LogoHeight, Text: ui.Text, Muted: ui.Muted, Accent: ui.Accent,
			Panel: ui.Panel, PanelRadius: ui.PanelRadius, FontFamily: ui.FontFamily, Radius: ui.Radius, Dark: ui.Dark,
			Button: toSetupButton(ui.Button), SecondaryButton: toSetupButton(ui.SecondaryButton),
		}
		var err error
		if info.Style.BackgroundImage, err = picture(ui.BackgroundImage, "background"); err != nil {
			return fmt.Errorf("windows.installer.ui.background_image: %w", err)
		}
		if info.Style.Logo, err = picture(ui.Logo, "logo"); err != nil {
			return fmt.Errorf("windows.installer.ui.logo: %w", err)
		}
	}
	b, err := json.MarshalIndent(info, "", "\t")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(payload, "setup.json"), b, 0o644); err != nil {
		return err
	}
	if nsis != "" {
		if err := copyFile(nsis, filepath.Join(payload, "setup.exe")); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, "main.go"), []byte(setupMain(c)), 0o644)
}

// setupMain is the setup window's main package: DefaultUI, or the
// project's own package.
func setupMain(c *config.Config) string {
	ui, imp := "setup.DefaultUI", ""
	if p := c.Windows.Installer.UIPackage; p != "" {
		ui, imp = "ui.Run", fmt.Sprintf("\tui %q\n", modulePath(c)+"/"+strings.TrimPrefix(filepath.ToSlash(filepath.Clean(p)), "./"))
	}
	return `// Code generated by giode for the setup program's window; DO NOT EDIT.

package main

import (
	"embed"

	"` + projectGiodeModule(c.Dir) + `/system/setup"
` + imp + `)

//go:embed payload
var payload embed.FS

func main() { setup.Main(payload, ` + ui + `) }
`
}

// modulePath is the project's module path, from its go.mod.
func modulePath(c *config.Config) string {
	b, err := os.ReadFile(filepath.Join(c.Dir, "go.mod"))
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	return ""
}

// checkSetupPackage reports whether the project's giode has the
// system/setup package the window is built with.
func checkSetupPackage(c *config.Config) error {
	cmd := exec.Command("go", "list", projectGiodeModule(c.Dir)+"/system/setup")
	cmd.Dir = c.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the setup's own window needs giode's system/setup package, in giode after its package reorganization; run giode upgrade:\n%s", strings.TrimSpace(string(out)))
	}
	return nil
}

// buildSetupUI builds the setup program with the app's own window at
// out: the NSIS setup at nsis embedded in it.
func buildSetupUI(c *config.Config, o buildOpts, opts installer.Options, nsis, out string) error {
	if err := checkSetupPackage(c); err != nil {
		return err
	}
	dir := filepath.Join(c.Dir, setupUIDir)
	os.RemoveAll(dir)
	defer cleanSetupUI(c)
	if err := writeSetupUI(c, dir, opts, nsis); err != nil {
		return err
	}
	uiOpts := buildOpts{release: o.release, arch: o.arch, output: out, pkg: "./" + setupUIDir, icon: c.Path(c.Windows.Installer.Icon)}
	_, err := buildTarget(c, "windows", uiOpts)
	return err
}

// cleanSetupUI removes the generated package, and .giode when it's left
// empty.
func cleanSetupUI(c *config.Config) {
	os.RemoveAll(filepath.Join(c.Dir, setupUIDir))
	os.Remove(filepath.Join(c.Dir, ".giode"))
}

const installerPreviewUsage = `
Usage: giode installer-preview

Opens the Windows setup program's own window ([windows.installer.ui] or
windows.installer.ui_package in giode.toml) on this computer, to design
it: every page as the setup shows it, with an installation that only
pretends - nothing is installed. Any computer that runs the project's
Giode app can preview it.
`

func cmdInstallerPreview(args []string) error {
	fs := flags("installer-preview", installerPreviewUsage)
	dir := fs.String("C", ".", "project directory")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadProject(*dir)
	if err != nil {
		return err
	}
	if !usesSetupUI(c) {
		return fmt.Errorf("giode.toml has no [windows.installer.ui] or windows.installer.ui_package: the setup uses NSIS's own window")
	}
	if err := checkSetupPackage(c); err != nil {
		return err
	}
	opts := installerOptions(c, filepath.Join(c.Dir, binaryName(c)+".exe"), "")
	d := filepath.Join(c.Dir, setupUIDir)
	os.RemoveAll(d)
	defer cleanSetupUI(c)
	if err := writeSetupUI(c, d, opts, ""); err != nil {
		return err
	}
	cmd := exec.Command("go", "run", "./"+setupUIDir)
	cmd.Dir, cmd.Stdout, cmd.Stderr = c.Dir, os.Stdout, os.Stderr
	return cmd.Run()
}

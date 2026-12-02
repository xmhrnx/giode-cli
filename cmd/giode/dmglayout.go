package main

import (
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "image/jpeg"
	_ "image/png"

	"github.com/xmhrnx/giode-cli/internal/config"
	"github.com/xmhrnx/giode-cli/internal/progress"
)

// dmgLayout is where the disk image's window shows its icons, resolved
// from macos.dmg.
type dmgLayout struct {
	// Volume is the disk's name; App the app bundle's file name.
	Volume, App string
	// Window is the content size and Origin the window's place on the
	// screen, in points.
	Window, Origin image.Point
	IconSize       int
	TextSize       int
	// Background is the background file's name in .background, or "".
	Background string
	// AppAt and ApplicationsAt center the icons; Links says whether the
	// Applications link is there.
	AppAt, ApplicationsAt image.Point
	Links                 bool
	// Files are more files: their names on the disk and positions.
	Files []dmgFile
}

type dmgFile struct {
	Name string
	At   image.Point
}

// finderTitleBar is the height of the Finder window's title bar, which
// the window's bounds include and its content doesn't.
const finderTitleBar = 28

// resolveDMGLayout fills in macos.dmg's defaults: the window takes the
// background's size (or 640x400), and the app and the Applications link
// sit across its middle, a quarter in from each side.
func resolveDMGLayout(c *config.Config, app string) (dmgLayout, error) {
	d := c.MacOS.DMG
	l := dmgLayout{
		Volume: c.App.Name, App: filepath.Base(app),
		Window: image.Pt(640, 400), Origin: image.Pt(200, 120),
		IconSize: 128, TextSize: 12, Links: !d.NoApplicationsLink,
	}
	if d.VolumeName != "" {
		l.Volume = d.VolumeName
	}
	if d.Background != "" {
		size, err := imageSize(c.Path(d.Background))
		if err != nil {
			return l, fmt.Errorf("macos.dmg.background: %w", err)
		}
		l.Window = size
		l.Background = "background" + strings.ToLower(filepath.Ext(d.Background))
		if d.Background2x != "" {
			l.Background = "background.tiff"
		}
	}
	pt := func(v []int, def image.Point) image.Point {
		if len(v) == 2 {
			return image.Pt(v[0], v[1])
		}
		return def
	}
	l.Window = pt(d.WindowSize, l.Window)
	l.Origin = pt(d.WindowPosition, l.Origin)
	if d.IconSize > 0 {
		l.IconSize = d.IconSize
	}
	if d.TextSize > 0 {
		l.TextSize = d.TextSize
	}
	l.AppAt = pt(d.AppPosition, image.Pt(l.Window.X/4, l.Window.Y/2))
	l.ApplicationsAt = pt(d.ApplicationsPosition, image.Pt(l.Window.X*3/4, l.Window.Y/2))
	for _, f := range d.Files {
		l.Files = append(l.Files, dmgFile{Name: filepath.Base(f.Path), At: pt(f.Position, image.Pt(l.Window.X/2, l.Window.Y*5/6))})
	}
	return l, nil
}

// imageSize is a picture's size in pixels.
func imageSize(path string) (image.Point, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.Point{}, err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return image.Point{}, err
	}
	return image.Pt(cfg.Width, cfg.Height), nil
}

// appleScriptString quotes s for AppleScript.
func appleScriptString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// layoutScript is the AppleScript that has Finder lay out the mounted
// disk's window: an icon view without toolbar or status bar, its size,
// the background and the icons' places. Finder keeps them in the disk's
// .DS_Store, which the image carries.
func layoutScript(l dmgLayout) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p(`tell application "Finder"`)
	p(`	tell disk %s`, appleScriptString(l.Volume))
	p(`		open`)
	p(`		set current view of container window to icon view`)
	p(`		set toolbar visible of container window to false`)
	p(`		set statusbar visible of container window to false`)
	p(`		set the bounds of container window to {%d, %d, %d, %d}`, l.Origin.X, l.Origin.Y, l.Origin.X+l.Window.X, l.Origin.Y+l.Window.Y+finderTitleBar)
	p(`		set opts to the icon view options of container window`)
	p(`		set arrangement of opts to not arranged`)
	p(`		set icon size of opts to %d`, l.IconSize)
	p(`		set text size of opts to %d`, l.TextSize)
	if l.Background != "" {
		p(`		set background picture of opts to file %s`, appleScriptString(".background:"+l.Background))
	}
	p(`		set position of item %s of container window to {%d, %d}`, appleScriptString(l.App), l.AppAt.X, l.AppAt.Y)
	if l.Links {
		p(`		set position of item "Applications" of container window to {%d, %d}`, l.ApplicationsAt.X, l.ApplicationsAt.Y)
	}
	for _, f := range l.Files {
		p(`		set position of item %s of container window to {%d, %d}`, appleScriptString(f.Name), f.At.X, f.At.Y)
	}
	p(`		close`)
	p(`		open`)
	p(`		update without registering applications`)
	p(`		delay 2`)
	p(`		close`)
	p(`	end tell`)
	p(`end tell`)
	return b.String()
}

// stageStyledDMG adds what macos.dmg asks for to the staging folder:
// the background (both sizes in one TIFF when there's a Retina one),
// more files and the disk's icon. The app and the Applications link are
// there already.
func stageStyledDMG(c *config.Config, stage, app string, l dmgLayout) error {
	d := c.MacOS.DMG
	if d.Background != "" {
		bg := filepath.Join(stage, ".background")
		if err := os.MkdirAll(bg, 0o755); err != nil {
			return err
		}
		if d.Background2x != "" {
			// One TIFF holding both, which Finder picks from by the
			// display's scale.
			if err := run(exec.Command("tiffutil", "-cathidpicheck", c.Path(d.Background), c.Path(d.Background2x), "-out", filepath.Join(bg, l.Background))); err != nil {
				return fmt.Errorf("macos.dmg.background_2x: %w", err)
			}
		} else if err := copyFile(c.Path(d.Background), filepath.Join(bg, l.Background)); err != nil {
			return err
		}
	}
	for _, f := range d.Files {
		if err := run(exec.Command("ditto", c.Path(f.Path), filepath.Join(stage, filepath.Base(f.Path)))); err != nil {
			return fmt.Errorf("macos.dmg.file %s: %w", f.Path, err)
		}
	}
	icon := filepath.Join(app, "Contents", "Resources", "icon.icns")
	if d.VolumeIcon != "" {
		icon = c.Path(d.VolumeIcon)
		if !strings.EqualFold(filepath.Ext(icon), ".icns") {
			made, err := pngToICNS(icon, stage)
			if err != nil {
				return fmt.Errorf("macos.dmg.volume_icon: %w", err)
			}
			icon = made
		}
	}
	if _, err := os.Stat(icon); err == nil {
		if err := copyFile(icon, filepath.Join(stage, ".VolumeIcon.icns")); err != nil {
			return err
		}
	}
	return nil
}

// pngToICNS makes an .icns from a PNG with sips and iconutil, in a
// folder of its own next to dir.
func pngToICNS(png, dir string) (string, error) {
	work, err := os.MkdirTemp(filepath.Dir(dir), "giode-icns-")
	if err != nil {
		return "", err
	}
	set := filepath.Join(work, "volume.iconset")
	if err := os.Mkdir(set, 0o755); err != nil {
		return "", err
	}
	for _, s := range []int{16, 32, 128, 256, 512} {
		for _, k := range []int{1, 2} {
			name := fmt.Sprintf("icon_%dx%d.png", s, s)
			if k == 2 {
				name = fmt.Sprintf("icon_%dx%d@2x.png", s, s)
			}
			px := fmt.Sprint(s * k)
			if err := run(exec.Command("sips", "-z", px, px, png, "--out", filepath.Join(set, name))); err != nil {
				return "", err
			}
		}
	}
	out := filepath.Join(work, "volume.icns")
	return out, run(exec.Command("iconutil", "-c", "icns", set, "-o", out))
}

// mountPointRE finds where hdiutil attach mounted a volume.
var mountPointRE = regexp.MustCompile(`(/Volumes/[^\n]+?)\s*$`)

// createStyledDMG makes the disk image at out with its window laid out:
// a writable image of stage, mounted for Finder to arrange (its layout
// lands in the disk's .DS_Store), then compressed. Finder needs a
// logged-in session; when it can't arrange the window, the image is
// made all the same, with a warning, in Finder's default layout.
func createStyledDMG(l dmgLayout, stage, out string) error {
	size, err := dirSize(stage)
	if err != nil {
		return err
	}
	rw := strings.TrimSuffix(out, ".dmg") + "-rw.dmg"
	os.Remove(rw)
	defer os.Remove(rw)
	err = retry(dmgAttempts, dmgPause, func() error {
		return run(exec.Command("hdiutil", "create", "-volname", l.Volume, "-srcfolder", stage, "-ov",
			"-fs", "HFS+", "-size", dmgSize(size), "-format", "UDRW", rw))
	}, func(attempt int, err error) {
		progress.Logf("hdiutil create failed (attempt %d of %d), trying again in %s:\n%v", attempt, dmgAttempts, dmgPause, err)
		detachLeftovers(l.Volume, rw)
		os.Remove(rw)
	})
	if err != nil {
		return err
	}
	attached, err := exec.Command("hdiutil", "attach", "-readwrite", "-noverify", "-noautoopen", rw).Output()
	if err != nil {
		return fmt.Errorf("hdiutil attach: %w", err)
	}
	var mount string
	for _, line := range strings.Split(string(attached), "\n") {
		if m := mountPointRE.FindStringSubmatch(line); m != nil {
			mount = strings.TrimSpace(m[1])
		}
	}
	if mount == "" {
		return fmt.Errorf("hdiutil attach: no mount point in:\n%s", attached)
	}
	detach := func() error {
		return retry(5, 2*time.Second, func() error {
			return exec.Command("hdiutil", "detach", mount).Run()
		}, func(int, error) {
			exec.Command("hdiutil", "detach", mount, "-force").Run()
		})
	}
	// Finder addresses the disk by the name it was mounted under, which
	// gets a number when another disk has the name.
	l.Volume = filepath.Base(mount)
	if _, err := os.Stat(filepath.Join(mount, ".VolumeIcon.icns")); err == nil {
		// The disk shows its own icon once flagged for it.
		if err := exec.Command("SetFile", "-a", "C", mount).Run(); err != nil {
			exec.Command("xcrun", "SetFile", "-a", "C", mount).Run()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	script := exec.CommandContext(ctx, "osascript", "-")
	script.Stdin = strings.NewReader(layoutScript(l))
	if msg, err := script.CombinedOutput(); err != nil {
		progress.Logf("warning: Finder couldn't lay out the disk image's window, which keeps Finder's default layout (it needs a logged-in session, and Terminal or the CI agent allowed to control Finder): %v %s", err, strings.TrimSpace(string(msg)))
	}
	cancel()
	exec.Command("chmod", "-Rf", "go-w", mount).Run()
	exec.Command("sync").Run()
	if err := detach(); err != nil {
		return fmt.Errorf("hdiutil detach %s: %w", mount, err)
	}
	os.Remove(out)
	return run(exec.Command("hdiutil", "convert", rw, "-format", "UDZO", "-imagekey", "zlib-level=9", "-o", out))
}

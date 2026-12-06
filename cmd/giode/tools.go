package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/xmhrnx/giode-cli/internal/installer"
)

const devicesUsage = `
Usage: giode devices

Lists connected Android devices and emulators, and on macOS the booted
iOS simulators and the iPhones and iPads paired with this Mac, with the
IDs giode run -device takes.
`

func cmdDevices(args []string) error {
	fs := flags("devices", devicesUsage)
	if _, err := parse(fs, args); err != nil {
		return err
	}
	fmt.Println("Android:")
	if adbPath, err := adb(); err != nil {
		fmt.Println("  ", err)
	} else if out, err := output(adbPath, "devices", "-l"); err != nil {
		fmt.Println("  ", err)
	} else {
		lines := strings.Split(out, "\n")[1:]
		if len(lines) == 0 || strings.TrimSpace(strings.Join(lines, "")) == "" {
			fmt.Println("   none connected (turn on USB debugging, or start an emulator)")
		}
		for _, l := range lines {
			if l = strings.TrimSpace(l); l != "" {
				fmt.Println("  ", l)
			}
		}
	}
	if runtime.GOOS == "darwin" {
		fmt.Println("iOS simulators (booted):")
		out, err := output("xcrun", "simctl", "list", "devices", "booted")
		if err != nil {
			fmt.Println("  ", err)
		}
		n := 0
		for l := range strings.SplitSeq(out, "\n") {
			if strings.Contains(l, "Booted") {
				fmt.Println("  ", strings.TrimSpace(l))
				n++
			}
		}
		if n == 0 {
			fmt.Println("   none booted (open Simulator.app)")
		}
		fmt.Println("iPhones and iPads:")
		switch devs, err := listIOSDevices(); {
		case !hasDevicectl():
			fmt.Println("   listing them needs Xcode 15 or later")
		case err != nil:
			fmt.Println("  ", err)
		case len(devs) == 0:
			fmt.Println("   none paired (connect one with a cable, unlock it and tap Trust)")
		default:
			fmt.Println(deviceList(devs))
		}
	}
	return nil
}

const keystoreUsage = `
Usage: giode keystore [options]

Creates an Android release keystore with keytool and points
android.keystore in giode.toml at it. Keep the file and its password
safe: Google Play only accepts updates signed with the same key (or, with
Play App Signing, the same upload key). The password is read from
$GIODE_KEYSTORE_PASS (or android.keystore_pass_env).
`

func cmdKeystore(args []string) error {
	fs := flags("keystore", keystoreUsage)
	dir := fs.String("C", ".", "project directory")
	out := fs.String("o", "release.keystore", "keystore file")
	alias := fs.String("alias", "release", "key alias")
	dname := fs.String("dname", "", `certificate subject (default "CN=<app name>")`)
	years := fs.Int("years", 30, "validity in years")
	fs.BoolVar(&verbose, "x", false, "print the commands run")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadProject(*dir)
	if err != nil {
		return err
	}
	pass := os.Getenv(c.Android.KeystorePassEnv)
	if len(pass) < 6 {
		return fmt.Errorf("set $%s to the keystore password (at least 6 characters)", c.Android.KeystorePassEnv)
	}
	path := c.Path(*out)
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	keytool, err := exec.LookPath("keytool")
	if jh := os.Getenv("JAVA_HOME"); jh != "" {
		keytool, err = filepath.Join(jh, "bin", "keytool"+exe()), nil
	}
	if err != nil {
		return errors.New("keytool wasn't found: install a JDK (giode doctor)")
	}
	if *dname == "" {
		*dname = "CN=" + strings.ReplaceAll(c.App.Name, ",", "")
	}
	cmd := command(c, keytool, "-genkeypair", "-keystore", path, "-alias", *alias,
		"-keyalg", "RSA", "-keysize", "2048", "-validity", fmt.Sprint(*years*365),
		"-storepass:env", c.Android.KeystorePassEnv, "-keypass:env", c.Android.KeystorePassEnv,
		"-dname", *dname)
	if err := run(cmd); err != nil {
		return err
	}
	if c.Android.Keystore == "" {
		if err := setKeystore(filepath.Join(c.Dir, "giode.toml"), *out); err != nil {
			return fmt.Errorf("created %s, but couldn't update giode.toml: %w", path, err)
		}
		fmt.Printf("Created %s and set android.keystore in giode.toml.\n", relPath(path))
	} else {
		fmt.Printf("Created %s. giode.toml's android.keystore still points at %s.\n", relPath(path), c.Android.Keystore)
	}
	fmt.Println("Build signed packages with: giode build -release aab")
	return nil
}

// setKeystore points android.keystore at path.
func setKeystore(tomlPath, keystore string) error {
	return setTOMLValue(tomlPath, "android", "keystore", filepath.ToSlash(keystore))
}

const upgradeUsage = `
Usage: giode upgrade [version]

Updates the project's giode dependency to the latest release (or the
given version) and tidies go.mod, bringing Gio along at the version giode
needs. The project's imports are rewritten first: the old module paths,
github.com/xmhrnx/giode (v0 and v1) and github.com/mehran9675/giode,
become github.com/xmhrnx/giode/v2 - from v2 on, Go puts the major
version in the module path - and packages giode has moved get their new
paths (elements and components moved under ui/, camera under media/,
notification under system/, ...). A replace of an old path with a local
folder in go.mod moves to the new path too.
`

func cmdUpgrade(args []string) error {
	fs := flags("upgrade", upgradeUsage)
	dir := fs.String("C", ".", "project directory")
	fs.BoolVar(&verbose, "x", false, "print the commands run")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	version := "latest"
	if len(pos) > 0 {
		version = pos[0]
	}
	// The version the project had, under whichever path it required.
	before, _ := output("go", "-C", *dir, "list", "-m", "-f", "{{.Version}}", projectGiodeModule(*dir))
	if n, err := moveGiodeImports(*dir); err != nil {
		return err
	} else if n > 0 {
		fmt.Printf("Rewrote giode imports in %d files.\n", n)
	}
	if moved, err := moveGiodeModFile(*dir); err != nil {
		return err
	} else if moved {
		fmt.Println("Moved go.mod to " + giodeModule + ".")
	}
	if version == "latest" {
		version = newestGiode()
		if semver.IsValid(before) && semver.IsValid(version) && semver.Compare(before, version) >= 0 {
			fmt.Printf("giode is up to date (%s).\n", before)
			return nil
		}
	}
	if err := run(command(nil, "go", "-C", *dir, "get", giodeModule+"@"+version)); err != nil {
		return err
	}
	if err := run(command(nil, "go", "-C", *dir, "mod", "tidy")); err != nil {
		return err
	}
	after, _ := output("go", "-C", *dir, "list", "-m", "-f", "{{.Version}}", giodeModule)
	if before == after {
		fmt.Printf("giode is up to date (%s).\n", after)
	} else {
		fmt.Printf("giode %s → %s\n", before, after)
	}
	return nil
}

// newestGiode returns giode's newest version as the repository itself
// reports it, or "latest" when that can't be found out (no git, no
// network, a GOPROXY that's off). proxy.golang.org caches @latest for a
// while after a tag is pushed and keeps answering with the previous
// release; asked for a specific version, it fetches it on demand.
func newestGiode() string {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Version}}", giodeModule+"@latest")
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GOPROXY=direct", "GO111MODULE=on", "GOWORK=off", "GOFLAGS=")
	if verbose {
		fmt.Fprintln(os.Stderr, "+ GOPROXY=direct", strings.Join(cmd.Args, " "))
	}
	out, err := cmd.Output()
	if v := strings.TrimSpace(string(out)); err == nil && semver.IsValid(v) {
		return v
	}
	return "latest"
}

// movedGiodePaths maps giode packages to where they moved when giode
// grouped its packages.
var movedGiodePaths = map[string]string{
	"elements": "ui/elements", "components": "ui/components", "styles": "ui/styles",
	"fonts": "ui/fonts", "i18n": "ui/i18n", "router": "ui/router", "state": "ui/state",
	"form": "ui/form", "richdoc": "ui/richdoc", "formula": "ui/formula",
	"datetime": "ui/datetime", "shortcut": "ui/shortcut",
	"audio": "media/audio", "camera": "media/camera", "video": "media/video",
	"gallery": "media/gallery", "takephoto": "media/takephoto", "screencap": "media/screencap",
	"ocr": "media/ocr", "dictate": "media/dictate",
	"notification": "system/notification", "background": "system/background",
	"biometric": "system/biometric", "printing": "system/printing",
	"spellcheck": "system/spellcheck", "telecom": "system/telecom",
	"multicast": "system/multicast", "android": "system/android", "pty": "system/pty",
	"update": "system/update", "crash": "system/crash", "settings": "system/settings",
	"host": "app/host",
	"auth": "services/auth", "push": "services/push", "store": "services/store",
	"review": "services/review", "support": "services/support", "rtc": "services/rtc",
	"mcp": "services/mcp",
}

// giodeImport matches an import of a giode package, under any of its
// module paths, in quotes. The current path comes first: it starts with
// v1's, and alternatives are tried in order.
var giodeImport = regexp.MustCompile(`"(` + strings.Join(quoteAll(append([]string{giodeModule}, legacyGiodeModules...)), "|") + `)(/[^"]*)?"`)

func quoteAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = regexp.QuoteMeta(s)
	}
	return out
}

// rewriteGiodeImports moves src's giode imports to the current module
// path and the packages' current paths.
func rewriteGiodeImports(src string) string {
	return giodeImport.ReplaceAllStringFunc(src, func(m string) string {
		sm := giodeImport.FindStringSubmatch(m)
		if sm[1] == giodeModule {
			return m
		}
		sub := sm[2]
		if first, rest, _ := strings.Cut(strings.TrimPrefix(sub, "/"), "/"); sub != "" {
			if to, ok := movedGiodePaths[first]; ok {
				sub = "/" + to
				if rest != "" {
					sub += "/" + rest
				}
			}
		}
		return `"` + giodeModule + sub + `"`
	})
}

// moveGiodeImports rewrites the project's imports of giode packages to
// the current module path and package paths, in its Go files, skipping
// hidden directories and vendor, and reports how many files changed.
func moveGiodeImports(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		moved := rewriteGiodeImports(string(b))
		if moved == string(b) {
			return nil
		}
		n++
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(path, []byte(moved), info.Mode().Perm())
	})
	return n, err
}

// moveGiodeModFile moves go.mod off the legacy giode module paths, once
// the imports are moved, and reports whether it changed it: it drops
// their requirements, which go get would otherwise still resolve (and
// fetch) though nothing imports them, and moves a replace with a local
// folder (a giode checkout being worked on) to giodeModule. Replaces
// with another module version are left alone: they name a release of
// the old path.
func moveGiodeModFile(dir string) (bool, error) {
	path := filepath.Join(dir, "go.mod")
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	f, err := modfile.Parse(path, b, nil)
	if err != nil {
		return false, err
	}
	// Copied out first: DropReplace clears the entries it drops.
	var local []modfile.Replace
	for _, r := range f.Replace {
		if slices.Contains(legacyGiodeModules, r.Old.Path) && r.New.Version == "" {
			local = append(local, *r)
		}
	}
	var required []string
	for _, r := range f.Require {
		if slices.Contains(legacyGiodeModules, r.Mod.Path) {
			required = append(required, r.Mod.Path)
		}
	}
	if len(local) == 0 && len(required) == 0 {
		return false, nil
	}
	for _, p := range required {
		if err := f.DropRequire(p); err != nil {
			return false, err
		}
	}
	for _, r := range local {
		if err := f.DropReplace(r.Old.Path, r.Old.Version); err != nil {
			return false, err
		}
		if err := f.AddReplace(giodeModule, "", r.New.Path, ""); err != nil {
			return false, err
		}
	}
	f.Cleanup()
	out, err := f.Format()
	if err != nil {
		return false, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(path, out, info.Mode().Perm())
}

const manifestUsage = `
Usage: giode manifest [android|ios|macos]

Prints what giode.toml adds to the Android manifest and the iOS and
macOS Info.plist, on top of what gogio generates, to check permissions
and usage texts before a build.
`

func cmdManifest(args []string) error {
	fs := flags("manifest", manifestUsage)
	dir := fs.String("C", ".", "project directory")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	c, err := loadProject(*dir)
	if err != nil {
		return err
	}
	which := map[string]bool{"android": true, "ios": true, "macos": true}
	if len(pos) > 0 {
		which = map[string]bool{}
		for _, p := range pos {
			which[p] = true
		}
	}
	if which["android"] {
		perms, manifest, app := c.AndroidExtras()
		fmt.Println("Android manifest additions:")
		for _, p := range perms {
			fmt.Printf("\t<uses-permission android:name=%q/>\n", p)
		}
		if manifest != "" {
			fmt.Println(indent(manifest))
		}
		if attrs := c.AndroidApplicationAttrs(); attrs != "" {
			fmt.Printf("\t<application%s>\n", attrs)
		}
		if app != "" {
			fmt.Println("\tin <application>:")
			fmt.Println(indent(app))
		}
		fmt.Println()
	}
	for _, p := range []struct {
		name string
		fn   func() (string, error)
	}{{"ios", c.IOSPlist}, {"macos", c.MacOSPlist}} {
		if !which[p.name] {
			continue
		}
		s, err := p.fn()
		if err != nil {
			return err
		}
		fmt.Printf("%s Info.plist additions:\n", map[string]string{"ios": "iOS", "macos": "macOS"}[p.name])
		if s == "" {
			fmt.Println("\t(none)")
		} else {
			fmt.Println(indent(s))
		}
		fmt.Println()
	}
	return nil
}

func indent(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = "\t" + strings.TrimLeft(l, "\t")
	}
	return strings.Join(lines, "\n")
}

const cleanUsage = `
Usage: giode clean

Removes the build output directory (app.output, dist by default).
`

func cmdClean(args []string) error {
	fs := flags("clean", cleanUsage)
	dir := fs.String("C", ".", "project directory")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadProject(*dir)
	if err != nil {
		return err
	}
	out := c.Path(c.App.Output)
	if filepath.Clean(out) == filepath.Clean(c.Dir) {
		return errors.New("app.output is the project directory; refusing to delete it")
	}
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	fmt.Println("Removed", relPath(out))
	return nil
}

const installerScriptUsage = `
Usage: giode installer-script > assets/installer.nsi.tmpl

Prints the NSIS script template giode builds the Windows setup program
from (giode build windows-installer). Save it, edit it - its pages,
texts, pictures, what it installs and registers - and point
windows.installer.script at it in giode.toml: the installer is then
built from your copy, with the same data (the app's name, files,
shortcuts, pages and options from giode.toml). Most changes need no
script: see the [windows.installer] settings.
`

func cmdInstallerScript(args []string) error {
	fs := flags("installer-script", installerScriptUsage)
	if _, err := parse(fs, args); err != nil {
		return err
	}
	fmt.Print(installer.Template())
	return nil
}

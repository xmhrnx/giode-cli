package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	_ "image/jpeg"

	"github.com/xmhrnx/giode-cli/internal/config"
	"github.com/xmhrnx/giode-cli/internal/giopatch"
	"github.com/xmhrnx/giode-cli/internal/gogio"
	"github.com/xmhrnx/giode-cli/internal/installer"
	"github.com/xmhrnx/giode-cli/internal/progress"
	"github.com/xmhrnx/giode-cli/internal/pwa"
	"github.com/xmhrnx/giode-cli/internal/sign"
	"golang.org/x/mod/modfile"
)

const buildUsage = `
Usage: giode build [options] [target...]

Builds the app in giode.toml for each target, into dist/<platform>. With
no target it builds for this computer's platform, like desktop:

	android   an APK for phones and tablets (dist/android/<App>.apk)
	aab       an Android App Bundle for Google Play (dist/android/<App>.aab)
	ios       an IPA for devices, signed with ios.profile (macOS only)
	ios-sim   an app for the iOS simulator (macOS only)
	macos     a universal (Apple silicon and Intel) macOS app bundle (macOS only)
	dmg       the app in a disk image with a link to Applications (macOS only)
	mas       the app for the Mac App Store: signed through its profile, in
	          the sandbox (macos.store), in a signed .pkg for Transporter
	          (macOS only)
	windows   a Windows executable with icon and manifest (from any OS)
	windows-installer
	          a Windows setup program (<App>-<version>-<arch>-setup.exe) with Start
	          menu shortcut and uninstaller, made with NSIS (from any OS)
	msix      an MSIX package for the Microsoft Store and App Installer
	          (from any OS; installable once signed)
	winget    the setup program and winget manifests for it (from any OS)
	linux     a Linux executable with a .desktop file and icon (Linux only)
	deb, rpm  Debian and RPM packages installing it under /usr, with menu
	          entry, icons and AppStream metadata (Linux only)
	appimage  an AppImage, with appimagetool (Linux only)
	flatpak   a Flatpak bundle with flatpak-builder, or its manifest
	          without it (Linux only)
	snap      a snap for the Snap Store, with snapcraft, or its project
	          without it (Linux only)
	flathub   a Flathub submission: a manifest building the app from its
	          git tag offline, with every Go module as a source (from any OS)
	web       a WebAssembly site (dist/web)
	desktop   this computer's platform
	all       every target this computer can build for app.platforms (all
	          platforms when empty), skipping, with the reason, those it lacks
	          the tools or settings for

Android and iOS builds add what giode.toml asks for to the manifest and
Info.plist: permissions, giode's background service (android.keep_alive),
usage texts, raw XML and plist keys.

-release builds for distribution, signed with the certificates in
giode.toml: Android with android.keystore, Windows executables and
installers with windows.signing (Authenticode), macOS with
macos.identity (and notarized with macos.notary_id). iOS device builds are
always signed with ios.profile. Without -release, Android uses the debug
key and the rest are unsigned.

Short names work too: apk, bundle, win, mac, sim, installer.

On a terminal, build shows each step as it runs - compiling Go for each
architecture, linking resources, signing, packing - with a spinner and
its time, then a summary of what it made. In CI logs and pipes it prints
a line per finished step; -x prints the commands instead.

Example:

	giode build android windows
	giode build -release aab windows-installer
`

// buildOpts are the options shared by build and run.
type buildOpts struct {
	release bool
	arch    string
	output  string
	work    bool
	args    []string
	// pkg builds another package of the project than app.package, and
	// icon gives it another icon: the setup program's window.
	pkg, icon string
}

func cmdBuild(args []string) error {
	fs := flags("build", buildUsage)
	var o buildOpts
	dir := fs.String("C", ".", "project directory")
	fs.BoolVar(&o.release, "release", false, "build for distribution, signed with the certificates in giode.toml")
	fs.StringVar(&o.arch, "arch", "", "comma separated GOARCHs to build (default: the target's set)")
	fs.StringVar(&o.output, "o", "", "output file or directory (one target only)")
	fs.BoolVar(&o.work, "work", false, "keep and print gogio's work directory")
	fs.BoolVar(&verbose, "x", false, "print the commands run")
	targets, err := parse(fs, args)
	if err != nil {
		return err
	}
	c, err := loadProject(*dir)
	if err != nil {
		if len(targets) == 0 {
			fs.Usage()
		}
		return err
	}
	cleanupViews, err := prepareViews(c)
	if err != nil {
		return err
	}
	defer cleanupViews()
	if len(targets) == 0 {
		targets = []string{hostTarget()}
	}
	if o.output != "" && len(targets) > 1 {
		return errors.New("-o works with one target only")
	}
	targets, skipped := expandTargets(c, targets)
	if len(targets) == 0 {
		return errors.New("nothing to build on this computer: " + strings.Join(skipped, "; "))
	}
	r := progress.Start(progress.Options{Plain: verbose})
	defer r.Stop()
	version := c.App.Version
	if c.App.Build > 0 {
		version += fmt.Sprintf(" (%d)", c.App.Build)
	}
	r.Header(c.App.Name, version, targets)
	for _, s := range skipped {
		progress.Logf("skipped %s", s)
	}
	var failed []string
	for i, t := range targets {
		r.Target(t, i+1, len(targets))
		out, err := buildTarget(c, t, o)
		if err != nil {
			failed = append(failed, t)
			r.TargetDone("", err)
			continue
		}
		r.TargetDone(relPath(out), nil)
	}
	r.Summary()
	if len(failed) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// targetNames are the targets build accepts, besides desktop and all.
var targetNames = []string{"android", "aab", "ios", "ios-sim", "macos", "dmg", "mas", "windows", "windows-installer", "msix", "winget", "linux", "deb", "rpm", "appimage", "flatpak", "flathub", "snap", "web"}

// targetAliases are short and alternative target names.
var targetAliases = map[string]string{
	"apk":           "android",
	"debian":        "deb",
	"AppImage":      "appimage",
	"bundle":        "aab",
	"mac":           "macos",
	"osx":           "macos",
	"darwin":        "macos",
	"win":           "windows",
	"exe":           "windows",
	"installer":     "windows-installer",
	"setup":         "windows-installer",
	"msi":           "windows-installer",
	"sim":           "ios-sim",
	"simulator":     "ios-sim",
	"ios-simulator": "ios-sim",
	"iphone":        "ios",
	"wasm":          "web",
	"js":            "web",
	"browser":       "web",
}

// canonical resolves a target alias.
func canonical(t string) string {
	t = strings.ToLower(t)
	if a, ok := targetAliases[t]; ok {
		return a
	}
	return t
}

// hostTarget is the desktop target for this computer.
func hostTarget() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	default:
		return "linux"
	}
}

// expandTargets resolves aliases, desktop and all. all is every target
// this computer can build for the app's platforms (app.platforms, all
// of them when empty); the targets it leaves out come back with why.
func expandTargets(c *config.Config, ts []string) (out, skipped []string) {
	for _, t := range ts {
		switch t = canonical(t); t {
		case "desktop":
			out = append(out, hostTarget())
		case "all":
			all, why := buildableTargets(c)
			out = append(out, all...)
			skipped = append(skipped, groupSkipped(why)...)
		default:
			out = append(out, t)
		}
	}
	seen := map[string]bool{}
	uniq := out[:0]
	for _, t := range out {
		if !seen[t] {
			seen[t] = true
			uniq = append(uniq, t)
		}
	}
	return uniq, skipped
}

// groupSkipped turns "android (no SDK)", "aab (no SDK)" into
// "android, aab: no SDK".
func groupSkipped(why []string) []string {
	var reasons []string
	byReason := map[string][]string{}
	for _, w := range why {
		t, reason, _ := strings.Cut(w, " (")
		reason = strings.TrimSuffix(reason, ")")
		if _, ok := byReason[reason]; !ok {
			reasons = append(reasons, reason)
		}
		byReason[reason] = append(byReason[reason], t)
	}
	out := make([]string, len(reasons))
	for i, r := range reasons {
		out[i] = strings.Join(byReason[r], ", ") + ": " + r
	}
	return out
}

// targetPlatform is the app.platforms entry a target builds for.
func targetPlatform(t string) string {
	switch t {
	case "android", "aab":
		return "android"
	case "ios", "ios-sim":
		return "ios"
	case "macos", "dmg", "mas", "mas-app":
		return "macos"
	case "windows", "windows-installer", "msix", "winget":
		return "windows"
	case "linux", "deb", "rpm", "appimage", "flatpak", "flathub", "snap":
		return "linux"
	}
	return t
}

// buildableTargets are the targets this computer has the tools for,
// and the reasons for the ones it hasn't.
func buildableTargets(c *config.Config) (targets, skipped []string) {
	has := func(tool string) bool { _, err := exec.LookPath(tool); return err == nil }
	add := func(t string, ok bool, why string) {
		if len(c.App.Platforms) > 0 && !contains(c.App.Platforms, targetPlatform(t)) {
			return
		}
		if ok {
			targets = append(targets, t)
		} else {
			skipped = append(skipped, t+" ("+why+")")
		}
	}
	darwin, linux := runtime.GOOS == "darwin", runtime.GOOS == "linux"
	android := androidHome() != ""
	add("android", android, "no Android SDK; see giode doctor")
	add("aab", android, "no Android SDK; see giode doctor")
	add("ios-sim", darwin, "needs macOS")
	add("ios", darwin && c.IOS.Profile != "", map[bool]string{true: "set ios.profile to sign device builds", false: "needs macOS"}[darwin])
	add("macos", darwin, "needs macOS")
	add("dmg", darwin, "needs macOS")
	add("windows", true, "")
	nsis := has("makensis")
	add("windows-installer", nsis, "needs NSIS (makensis)")
	switch {
	case !nsis:
		add("winget", false, "needs NSIS (makensis)")
	case c.Windows.Winget.InstallerURL == "":
		add("winget", false, "set windows.winget.installer_url")
	default:
		add("winget", true, "")
	}
	add("msix", c.Windows.MSIX.Publisher != "", "set windows.msix.publisher")
	add("linux", linux, "needs Linux")
	add("deb", linux, "needs Linux")
	add("rpm", linux, "needs Linux")
	add("appimage", linux && has("appimagetool"), map[bool]string{true: "needs appimagetool", false: "needs Linux"}[linux])
	add("flatpak", linux && has("flatpak-builder"), map[bool]string{true: "needs flatpak-builder", false: "needs Linux"}[linux])
	add("snap", linux && has("snapcraft"), map[bool]string{true: "needs snapcraft", false: "needs Linux"}[linux])
	add("web", true, "")
	return targets, skipped
}

// built remembers this run's outputs, so packages reuse the program a
// target before them built (windows for its installer, msix and
// winget; linux for deb and rpm; macos for dmg).
var builtOutputs = map[string]string{}

// buildTarget builds one target and returns the output path.
func buildTarget(c *config.Config, target string, o buildOpts) (string, error) {
	key := fmt.Sprintf("%s|%s|%t|%s", c.Dir, target, o.release, o.arch)
	if o.output == "" && !o.work && len(o.args) == 0 {
		if out, ok := builtOutputs[key]; ok {
			if _, err := os.Stat(out); err == nil {
				return out, nil
			}
		}
		out, err := buildTargetUncached(c, target, o)
		if err == nil {
			builtOutputs[key] = out
		}
		return out, err
	}
	return buildTargetUncached(c, target, o)
}

func buildTargetUncached(c *config.Config, target string, o buildOpts) (string, error) {
	if c.App.Licenses != "" && !licensesWritten[c.Dir] {
		licensesWritten[c.Dir] = true
		if _, err := writeLicenses(c, c.Path(c.App.Licenses)); err != nil {
			return "", fmt.Errorf("app.licenses: %w", err)
		}
	}
	switch target {
	case "linux":
		return buildLinux(c, o)
	case "windows-installer":
		return buildWindowsInstaller(c, o)
	case "deb", "rpm", "appimage", "flatpak", "snap":
		return buildLinuxPackage(c, target, o)
	case "flathub":
		return buildFlathub(c, o)
	case "msix":
		return buildMSIX(c, o)
	case "dmg":
		return buildDMG(c, o)
	case "winget":
		return buildWinget(c, o)
	case "mas":
		return buildMAS(c, o)
	case "android", "aab", "ios", "ios-sim", "macos", "mas-app", "windows", "web":
	default:
		return "", fmt.Errorf("unknown target %q; targets: %s, desktop, all", target, strings.Join(targetNames, ", "))
	}
	g, err := gogioOptions(c, target, o)
	if err != nil {
		return "", err
	}
	// gogio runs go in the working directory.
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if err := os.Chdir(c.Dir); err != nil {
		return "", err
	}
	defer os.Chdir(wd)
	gb, err := prepareGio(c, target)
	if err != nil {
		return "", err
	}
	defer gb.cleanup()
	g.ModFile, g.Tags = gb.modfile, gb.tags
	if g.Simulator {
		// The simulator's Metal shaders, on Apple silicon too.
		g.Tags = addTag(g.Tags, giopatch.TagIOSSimulator)
	}
	if target == "macos" || target == "mas-app" {
		g.MacBundle = macBundleLibs(c)
	}
	symbols := ""
	if (target == "android" || target == "aab") && o.release {
		// Release builds keep the native libraries' symbols for the Play
		// Console, which symbolizes crash reports with them.
		if symbols, err = os.MkdirTemp("", "giode-symbols-"); err != nil {
			return "", err
		}
		defer os.RemoveAll(symbols)
		g.SymbolsDir = symbols
	}
	pkg := pkgPath(c)
	if o.pkg != "" {
		pkg = o.pkg
		if o.icon != "" {
			g.Icon = o.icon
		}
	}
	if err := gogio.Build(pkg, g); err != nil {
		return "", err
	}
	if symbols != "" {
		zip := filepath.Join(filepath.Dir(g.Output), "native-debug-symbols.zip")
		if err := zipTree(symbols, zip); err != nil {
			return "", fmt.Errorf("native debug symbols: %w", err)
		}
		progress.Logf("native debug symbols: %s (upload to the Play Console with the bundle)", relPath(zip))
	}
	if target == "web" && (c.Web.PWA == nil || *c.Web.PWA) {
		err := pwa.Make(pwa.App{
			Name: c.App.Name, ShortName: c.Web.ShortName, Description: c.App.Description, ID: c.App.ID,
			Icon: c.Path(c.App.Icon), ThemeColor: c.Web.ThemeColor, BackgroundColor: c.Web.BackgroundColor,
		}, g.Output)
		if err != nil {
			return "", fmt.Errorf("making the PWA: %w", err)
		}
	}
	if target == "windows" && o.pkg == "" {
		if _, err := windowsDLLs(c, g.Output); err != nil {
			return "", err
		}
	}
	if target == "windows" && o.release {
		if err := signWindows(c, g.Output); err != nil {
			return "", err
		}
	}
	return g.Output, nil
}

// signWindows signs a release executable or installer when
// windows.signing is set up, and says so when it isn't.
func signWindows(c *config.Config, file string) error {
	if !c.Windows.Signing.Configured() {
		progress.Logf("%s is unsigned; set windows.signing in giode.toml so Windows doesn't warn about it", filepath.Base(file))
		return nil
	}
	sign.Verbose = verbose
	if err := sign.Windows(c, file, c.App.Name); err != nil {
		return fmt.Errorf("signing %s: %w", filepath.Base(file), err)
	}
	if !progress.Running() {
		fmt.Printf("  signed %s\n", filepath.Base(file))
	}
	return nil
}

// buildWindowsInstaller builds the Windows executable and a setup
// program installing it.
func buildWindowsInstaller(c *config.Config, o buildOpts) (string, error) {
	exeOpts := o
	exeOpts.output = ""
	exe, err := buildTarget(c, "windows", exeOpts)
	if err != nil {
		return "", err
	}
	out := filepath.Join(filepath.Dir(exe), fmt.Sprintf("%s-%s-%s-setup.exe", binaryName(c), c.App.Version, windowsArch(c, o)))
	if o.output != "" {
		out, _ = filepath.Abs(o.output)
	}
	opts := installerOptions(c, exe, out)
	if opts.Files, err = windowsDLLs(c, exe); err != nil {
		return "", err
	}
	for _, ft := range c.WindowsFileTypes() {
		opts.FileTypes = append(opts.FileTypes, installer.FileType{ProgID: ft.ProgID, Name: ft.Name, Extensions: ft.Extensions, Icon: ft.Icon})
	}
	for _, v := range c.WindowsVerbs() {
		opts.ContextMenu = append(opts.ContextMenu, installer.Verb{Key: v.Key, Label: v.Label, ID: v.ID, Arg: v.Arg, CLSID: v.CLSID})
	}
	if usesSetupUI(c) {
		// NSIS installs, silently, inside the app's own setup window.
		work, err := os.MkdirTemp("", "giode-setup-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(work)
		opts.Output = filepath.Join(work, "setup.exe")
		if err := installer.Build(opts); err != nil {
			return "", err
		}
		if o.release {
			if err := signWindows(c, opts.Output); err != nil {
				return "", err
			}
		}
		// Signed by buildTarget, for a release.
		return out, buildSetupUI(c, o, opts, opts.Output, out)
	}
	if err := installer.Build(opts); err != nil {
		return "", err
	}
	if o.release {
		if err := signWindows(c, out); err != nil {
			return "", err
		}
	}
	return out, nil
}

// installerOptions are the setup program's options from giode.toml, for
// the app's program exe and the setup at out; Files, FileTypes and the
// context menu are added by the build.
func installerOptions(c *config.Config, exe, out string) installer.Options {
	inst := c.Windows.Installer
	opts := installer.Options{
		Name: c.App.Name, ID: c.App.ID, Version: c.App.Version,
		Publisher: c.App.Publisher, Website: c.App.Website,
		Exe: exe, Icon: c.Path(c.App.Icon), License: c.Path(inst.License),
		PerMachine: inst.PerMachine, DesktopShortcut: inst.DesktopShortcut,
		Firewall: inst.Firewall, FirewallPublic: inst.FirewallPublic,
		StartMenu: config.On(inst.StartMenu, true), ChooseShortcuts: inst.ChooseShortcuts,
		RunAfterInstall: config.On(inst.RunAfterInstall, true), Pages: inst.Pages,
		InstallerIcon: c.Path(inst.Icon), WelcomeImage: c.Path(inst.WelcomeImage), HeaderImage: c.Path(inst.HeaderImage),
		WelcomeTitle: inst.WelcomeTitle, WelcomeText: inst.WelcomeText,
		FinishTitle: inst.FinishTitle, FinishText: inst.FinishText,
		Script: c.Path(inst.Script),
		Output: out, Verbose: verbose,
	}
	for _, p := range inst.CustomPages {
		opts.CustomPages = append(opts.CustomPages, installer.Page{ID: p.ID, Title: p.Title, Subtitle: p.Subtitle, Text: p.Text, Image: c.Path(p.Image)})
	}
	for _, ch := range inst.Options {
		opts.Choices = append(opts.Choices, installer.Choice{ID: ch.ID, Label: ch.Label, Default: ch.Default})
	}
	return opts
}

// gogioOptions turns giode.toml into gogio options for a target.
func gogioOptions(c *config.Config, target string, o buildOpts) (gogio.Options, error) {
	g := gogio.Options{
		AppID:         c.App.ID,
		Name:          binaryName(c),
		Version:       c.GogioVersion(),
		Tags:          c.App.Tags,
		Ldflags:       desktopLdflags(c, target),
		Schemes:       c.App.Schemes,
		Arch:          o.arch,
		PrintCommands: verbose,
		KeepWorkdir:   o.work,
		Args:          o.args,
	}
	if icon := c.Path(c.App.Icon); icon != "" {
		if err := checkIcon(icon); err != nil {
			return g, err
		}
		g.Icon = icon
	}
	var platform, file string
	switch target {
	case "android", "aab":
		if err := ensureAndroidHome(); err != nil {
			return g, err
		}
		g.Target = "android"
		g.MinSDK, g.TargetSDK = c.Android.MinSDK, c.Android.TargetSDK
		g.Queries = c.Android.Queries
		if g.Arch == "" && len(c.Android.Arch) > 0 {
			g.Arch = strings.Join(c.Android.Arch, ",")
		}
		perms, manifest, app := c.AndroidExtras()
		g.Extras = gogio.Extras{AndroidPermissions: perms, AndroidManifest: manifest, AndroidApplication: app, AndroidApplicationAttrs: c.AndroidApplicationAttrs(), AndroidActivity: c.AndroidActivityXML(),
			SplashColor: c.App.SplashColor, SplashColorLight: c.App.SplashColorLight}
		values, err := c.GoogleServicesXML()
		if err != nil {
			return g, err
		}
		g.Extras.AndroidValues = values
		g.AndroidDependencies, g.AndroidRepos = c.Android.Dependencies, c.Android.Repositories
		for _, l := range c.Android.Libraries {
			g.AndroidLibs = append(g.AndroidLibs, c.Path(l))
		}
		java, err := javaSources(c)
		if err != nil {
			return g, err
		}
		g.Extras.AndroidJava = java
		g.Extras.AndroidIcon = gogio.AdaptiveIcon{
			Foreground: pathOrEmpty(c, c.Android.IconForeground),
			Background: c.Android.IconBackground,
			Monochrome: pathOrEmpty(c, c.Android.IconMonochrome),
		}
		if bg := c.Android.IconBackground; bg != "" && !strings.HasPrefix(bg, "#") {
			g.Extras.AndroidIcon.Background = c.Path(bg)
		}
		if o.release {
			if c.Android.Keystore == "" {
				return g, errors.New("-release needs android.keystore in giode.toml (giode keystore creates one)")
			}
			g.SignKey = c.Path(c.Android.Keystore)
			g.SignPass = os.Getenv(c.Android.KeystorePassEnv)
			if g.SignPass == "" {
				return g, fmt.Errorf("-release needs the keystore password in $%s", c.Android.KeystorePassEnv)
			}
		}
		platform, file = "android", binaryName(c)+".apk"
		if target == "aab" {
			file = binaryName(c) + ".aab"
		}
	case "ios", "ios-sim":
		if err := iosIcon(c, &g); err != nil {
			return g, err
		}
		if runtime.GOOS != "darwin" {
			return g, errors.New("iOS builds need macOS and Xcode")
		}
		g.Target = "ios"
		g.MinSDK = c.IOS.MinOS
		if g.MinSDK == 0 {
			g.MinSDK = 15
		}
		plist, err := c.IOSPlist()
		if err != nil {
			return g, err
		}
		privacy, err := c.PrivacyManifest()
		if err != nil {
			return g, err
		}
		g.Extras = gogio.Extras{InfoPlist: plist, PrivacyManifest: privacy, Entitlements: c.IOSEntitlements(),
			SplashColor: c.App.SplashColor, SplashColorLight: c.App.SplashColorLight}
		if img := c.IOS.LaunchImage; img != "" {
			img = c.Path(img)
			if err := checkLaunchImage(img); err != nil {
				return g, fmt.Errorf("ios.launch_image: %w", err)
			}
			g.Extras.LaunchImage = img
		}
		if c.App.ShareTarget {
			ext := &gogio.ShareExtension{AppGroup: c.IOSAppGroup(), Scheme: c.IOSShareScheme()}
			if target == "ios" {
				if c.IOS.ShareProfile == "" {
					return g, errors.New("device builds with app.share_target need ios.share_profile, a provisioning profile for the share extension (bundle ID " + c.App.ID + ".share, App Group " + c.IOSAppGroup() + ")")
				}
				ext.Profile = c.Path(c.IOS.ShareProfile)
			}
			g.Extras.ShareExtension = ext
			g.Schemes = append(append([]string(nil), g.Schemes...), c.IOSShareScheme())
		}
		platform, file = "ios", binaryName(c)+".ipa"
		if target == "ios-sim" {
			// For the simulator whatever the architectures: arm64 for
			// Apple silicon Macs and amd64 for Intel ones, both by
			// default.
			g.Simulator = true
			file = binaryName(c) + ".app"
		} else {
			if c.IOS.Profile == "" {
				return g, errors.New("device builds need ios.profile, a provisioning profile, in giode.toml; use ios-sim for the simulator")
			}
			g.SignKey = c.Path(c.IOS.Profile)
		}
	case "macos", "mas-app":
		if runtime.GOOS != "darwin" {
			return g, errors.New("macOS app bundles need macOS")
		}
		g.Target = "macos"
		g.MinSDK = c.MacOS.MinOS
		plist, err := c.MacOSPlist()
		if err != nil {
			return g, err
		}
		privacy, err := c.PrivacyManifest()
		if err != nil {
			return g, err
		}
		g.Extras = gogio.Extras{InfoPlist: plist, PrivacyManifest: privacy, Entitlements: c.MacOSEntitlements()}
		if target == "mas-app" {
			// The Mac App Store's: signed through its profile, in the
			// sandbox, not notarized (the store reviews it instead).
			profile := c.MacOS.Store.Profile
			if profile == "" {
				profile = c.MacOS.Profile
			}
			if profile == "" {
				return g, errors.New("Mac App Store builds need the store's provisioning profile: macos.store.profile (or macos.profile)")
			}
			g.SignKey = c.Path(profile)
			maps.Copy(g.Extras.Entitlements, c.StoreEntitlements())
			platform, file = "macos/appstore", binaryName(c)+".app"
			break
		}
		if o.release {
			if c.MacOS.Identity == "" && c.MacOS.Profile == "" {
				if id := developerIDIdentity(); id != "" {
					progress.Logf("signing with %s from the keychain (macos.identity isn't set)", id)
					c.MacOS.Identity = id
				}
			}
			if c.MacOS.NotaryID != "" && c.MacOS.NotaryTeamID == "" {
				c.MacOS.NotaryTeamID = identityTeam(c.MacOS.Identity)
			}
			switch {
			case c.MacOS.Identity != "":
				// Developer ID, for the .app and .dmg people download.
				g.SignKey = c.MacOS.Identity
			case c.MacOS.Profile != "":
				g.SignKey = c.Path(c.MacOS.Profile)
			default:
				progress.Logf("the app is unsigned; set macos.identity in giode.toml so Gatekeeper lets it open")
			}
			if c.MacOS.NotaryID == "" && g.SignKey != "" {
				progress.Logf("the app is signed but not notarized: macOS won't open it once downloaded; set macos.notary_id (or $GIODE_NOTARY_ID) and $%s", c.MacOS.NotaryPassEnv)
			}
			if c.MacOS.NotaryID != "" {
				if g.SignKey == "" {
					return g, errors.New("notarizing needs a signed app: set macos.identity")
				}
				if c.MacOS.NotaryTeamID == "" {
					return g, errors.New("notarizing needs the team ID: set macos.notary_team_id (or $GIODE_NOTARY_TEAM_ID)")
				}
				g.NotaryID, g.NotaryTeamID = c.MacOS.NotaryID, c.MacOS.NotaryTeamID
				g.NotaryPass = os.Getenv(c.MacOS.NotaryPassEnv)
			}
		}
		platform, file = "macos", binaryName(c)+".app"
	case "windows":
		g.Target = "windows"
		if g.Arch == "" {
			g.Arch = c.Windows.Arch
		}
		if g.Arch == "" {
			g.Arch = "amd64"
		}
		g.Env = c.WindowsCgoEnv()
		platform, file = "windows", binaryName(c)+".exe"
	case "web":
		g.Target = "js"
		platform, file = "web", ""
	}
	if o.output != "" {
		g.Output = o.output
		if !filepath.IsAbs(g.Output) {
			wd, _ := os.Getwd()
			g.Output = filepath.Join(wd, g.Output)
		}
		return g, nil
	}
	d, err := outDir(c, platform)
	if err != nil {
		return g, err
	}
	g.Output = filepath.Join(d, file)
	if target == "windows" && g.Arch != "amd64" {
		g.Output = filepath.Join(d, binaryName(c)+"-"+g.Arch+".exe")
	}
	if target == "web" {
		g.Output = d
	}
	return g, nil
}

// iosIcon makes g use ios.icon, when set, rather than app.icon. iOS
// shows an icon's transparent pixels white (the App Store refuses
// transparency, so they're filled): ios.icon must be opaque, and an
// app.icon with transparency gets a warning.
func iosIcon(c *config.Config, g *gogio.Options) error {
	if c.IOS.Icon == "" {
		if g.Icon != "" {
			if t, err := hasTransparency(g.Icon); err == nil && t {
				progress.Logf("app.icon %s has transparent pixels, which iOS shows white; set ios.icon to an opaque square for iOS", g.Icon)
			}
		}
		return nil
	}
	icon := c.Path(c.IOS.Icon)
	if err := checkIcon(icon); err != nil {
		return fmt.Errorf("ios.icon: %w", err)
	}
	t, err := hasTransparency(icon)
	if err != nil {
		return fmt.Errorf("ios.icon %s: %w", icon, err)
	}
	if t {
		return fmt.Errorf("ios.icon %s has transparent pixels, which iOS shows white: fill the whole square (iOS rounds the corners itself)", icon)
	}
	g.Icon = icon
	return nil
}

// checkLaunchImage checks that path is a PNG that iOS's launch screen
// can show: as the @3x image, at least 3 pixels each way.
func checkLaunchImage(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if format != "png" {
		return fmt.Errorf("%s is a %s image, not a PNG", path, format)
	}
	if cfg.Width < 3 || cfg.Height < 3 {
		return fmt.Errorf("%s is %dx%d pixels; the @3x image needs at least 3x3", path, cfg.Width, cfg.Height)
	}
	return nil
}

// hasTransparency reports whether the image at path has a pixel that
// isn't fully opaque.
func hasTransparency(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return false, err
	}
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return !o.Opaque(), nil
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a != 0xffff {
				return true, nil
			}
		}
	}
	return false, nil
}

// checkIcon reports an icon the stores and launchers would reject.
func checkIcon(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("app.icon: %w", err)
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return fmt.Errorf("app.icon %s: %w", path, err)
	}
	if cfg.Width != cfg.Height {
		return fmt.Errorf("app.icon %s is %dx%d; it must be square", path, cfg.Width, cfg.Height)
	}
	if cfg.Width < 512 {
		progress.Logf("app.icon %s is %dx%d; stores want at least 512x512 (1024x1024 for the App Store)", path, cfg.Width, cfg.Height)
	}
	return nil
}

// buildLinux builds a Linux executable with a .desktop file and icon.
// Gio needs cgo on Linux, so this builds on Linux only.
func buildLinux(c *config.Config, o buildOpts) (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("Linux builds need a Linux computer (Gio uses cgo for Wayland and X11); build in a Linux VM, container or CI")
	}
	d, err := outDir(c, "linux")
	if err != nil {
		return "", err
	}
	bin := filepath.Join(d, strings.ToLower(binaryName(c)))
	if o.output != "" {
		bin, _ = filepath.Abs(o.output)
		d = filepath.Dir(bin)
	}
	ldflags := strings.TrimSpace("-s -w -X gioui.org/app.ID=" + c.LinuxID() + " " + desktopLdflags(c, "linux") + " " + linuxRpathLdflag(c, filepath.Base(bin)))
	gb, err := prepareGio(c, "linux")
	if err != nil {
		return "", err
	}
	defer gb.cleanup()
	args := append([]string{"build", "-trimpath", "-ldflags", ldflags, "-o", bin}, gb.goArgs()...)
	cmd := command(c, "go", append(args, pkgPath(c))...)
	if o.arch != "" {
		cmd.Env = append(os.Environ(), "GOARCH="+o.arch)
	}
	if err := run(cmd); err != nil {
		return "", err
	}
	libs, err := nativeLibs(c, "linux", bin)
	if err != nil {
		return "", err
	}
	if _, err := copyLibs(libs, filepath.Join(d, "lib")); err != nil {
		return "", err
	}
	if icon := c.Path(c.App.Icon); icon != "" {
		if err := writeLinuxIcon(icon, filepath.Join(d, c.LinuxID()+".png")); err != nil {
			return "", err
		}
	}
	cats := "Utility;"
	if len(c.Linux.Categories) > 0 {
		cats = strings.Join(c.Linux.Categories, ";") + ";"
	}
	desktop := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nExec=%s %%U\nIcon=%s\nCategories=%s\nTerminal=false\n",
		c.App.Name, filepath.Base(bin), c.LinuxID(), cats)
	types, _ := c.LinuxMIMETypes(filepath.Base(bin))
	for _, s := range c.App.Schemes {
		types = append(types, "x-scheme-handler/"+s)
	}
	if len(types) > 0 {
		desktop += "MimeType=" + strings.Join(types, ";") + ";\n"
	}
	if err := os.WriteFile(filepath.Join(d, c.LinuxID()+".desktop"), []byte(desktop), 0o644); err != nil {
		return "", err
	}
	return bin, nil
}

// writeLinuxIcon copies the icon as PNG, as desktop environments
// expect.
func writeLinuxIcon(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	err = png.Encode(out, img)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// desktopLdflags returns the linker flags for a target: app.ldflags,
// plus on desktops the context actions and update settings.
func desktopLdflags(c *config.Config, target string) string {
	flags := versionLdflags(c) + " " + strings.NewReplacer(
		"{version}", c.App.Version,
		"{build}", strconv.Itoa(c.App.Build),
		"{id}", c.App.ID,
	).Replace(c.App.Ldflags)
	switch target {
	case "windows", "macos", "linux":
		flags += " " + c.ContextActionsLdflag() + " " + c.UpdateLdflags()
	case "mas-app":
		// The store updates the app: no update feed.
		flags += " " + c.ContextActionsLdflag()
	}
	return strings.Join(withLegacyGiodePath(strings.Fields(flags)), " ")
}

// giodeModule is the giode library's module path. From v2 on, Go puts
// the major version in the path.
const giodeModule = "github.com/xmhrnx/giode/v2"

// legacyGiodeModules are the module paths giode had before, which apps
// not yet moved with giode upgrade still import: v0 and v1, and the
// path before the GitHub account was renamed.
var legacyGiodeModules = []string{"github.com/xmhrnx/giode", "github.com/mehran9675/giode"}

// projectGiodeModule returns the giode module path the project in dir
// requires, from its go.mod: giodeModule, or a legacy one for an app
// not yet upgraded. giodeModule when go.mod names none.
func projectGiodeModule(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return giodeModule
	}
	f, err := modfile.ParseLax("go.mod", b, nil)
	if err != nil {
		return giodeModule
	}
	have := map[string]bool{}
	for _, r := range f.Require {
		have[r.Mod.Path] = true
	}
	for _, p := range append([]string{giodeModule}, legacyGiodeModules...) {
		if have[p] {
			return p
		}
	}
	return giodeModule
}

// movedGiodePackages maps giode packages whose variables the CLI sets
// to where they were before giode grouped its packages (app was the
// root package, system/update was update).
var movedGiodePackages = map[string]string{
	giodeModule + "/app.":           giodeModule + ".",
	giodeModule + "/system/update.": giodeModule + "/update.",
}

// withLegacyGiodePath repeats each -X setting of a giode variable under
// the package's earlier path and the legacy module paths, so apps on an
// older giode or still importing an old module get them too: the
// linker ignores -X for a package the program doesn't contain.
func withLegacyGiodePath(fields []string) []string {
	var moved []string
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] != "-X" {
			continue
		}
		for now, before := range movedGiodePackages {
			if rest, ok := strings.CutPrefix(fields[i+1], now); ok {
				moved = append(moved, "-X", before+rest)
			}
		}
	}
	fields = append(fields, moved...)
	out := fields
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] != "-X" {
			continue
		}
		v := fields[i+1]
		if rest, ok := strings.CutPrefix(v, giodeModule); ok && (strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "/")) {
			for _, legacy := range legacyGiodeModules {
				out = append(out, "-X", legacy+rest)
			}
		}
	}
	return out
}

// versionLdflags sets app.AppVersion and app.AppBuild, so the app
// can show the version it was built as (the release tag in CI, through
// $GIODE_VERSION), and app.AppID and the app name, which name its
// login entry. Apps
// on a giode without them link as before: -X ignores missing
// variables.
func versionLdflags(c *config.Config) string {
	flags := fmt.Sprintf("-X %[1]s/app.AppVersion=%[2]s -X %[1]s/app.AppBuild=%[3]d", giodeModule, c.App.Version, c.App.Build)
	if c.App.ID != "" && !strings.ContainsAny(c.App.ID, " \t'\"") {
		flags += " -X " + giodeModule + "/app.AppID=" + c.App.ID
	}
	if c.App.Name != "" {
		// Base64, as names have spaces that would split -ldflags.
		flags += " -X " + giodeModule + "/app.buildAppName=" + base64.URLEncoding.EncodeToString([]byte(c.App.Name))
	}
	return flags
}

// licensesWritten records projects whose app.licenses this run already
// refreshed.
var licensesWritten = map[string]bool{}

// javaSources returns the .java files android.java names: files, and
// directories searched recursively.
func javaSources(c *config.Config) ([]string, error) {
	var files []string
	for _, p := range c.Android.Java {
		root := c.Path(p)
		st, err := os.Stat(root)
		if err != nil {
			return nil, fmt.Errorf("android.java: %w", err)
		}
		if !st.IsDir() {
			files = append(files, root)
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".java") {
				files = append(files, path)
			}
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("android.java: %w", err)
		}
	}
	return files, nil
}

// pathOrEmpty resolves a giode.toml path, keeping "" unset.
func pathOrEmpty(c *config.Config, p string) string {
	if p == "" {
		return ""
	}
	return c.Path(p)
}

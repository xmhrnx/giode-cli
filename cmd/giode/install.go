package main

import (
	"github.com/xmhrnx/giode-cli/internal/prompt"
	"github.com/xmhrnx/giode-cli/internal/toolinstall"

	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// The Android SDK packages giode doctor install sets up, and doctor's
// fixes name, as the Android CLI (android sdk install) names them;
// sdkmanager's names have ";" for "/".
const (
	androidPlatform   = "platforms/android-35"
	androidBuildTools = "build-tools/35.0.0"
	androidNDK        = "ndk/27.2.12479018"
	androidPlatTools  = "platform-tools"
	// jdkMajor is the JDK giode downloads when none is installed.
	jdkMajor = 17
	// managedJDK is the folder in the Android SDK that holds the JDK
	// giode downloaded.
	managedJDK = "giode-jdk"
)

// installTargets are giode doctor install's targets.
var installTargets = []string{"android", "linux", "windows", "macos", "ios", "all"}

// toolSetup runs giode doctor install.
type toolSetup struct {
	// yes installs without asking, and accepts the Android SDK
	// licenses.
	yes  bool
	term *prompt.Terminal
}

func cmdInstall(targets []string, yes bool) error {
	if len(targets) == 0 {
		return fmt.Errorf("say what to install: giode doctor install %s", strings.Join(installTargets, "|"))
	}
	var want []string
	add := func(t string) {
		if !slices.Contains(want, t) {
			want = append(want, t)
		}
	}
	for _, t := range targets {
		switch t = strings.ToLower(t); t {
		case "android", "linux", "windows", "macos", "ios":
			add(t)
		case "aab", "apk":
			add("android")
		case "windows-installer":
			add("windows")
		case "ios-sim":
			add("ios")
		case "all":
			add("android")
			add("windows")
			switch runtime.GOOS {
			case "linux":
				add("linux")
			case "darwin":
				add("macos")
				add("ios")
			}
		default:
			return fmt.Errorf("unknown target %q: giode doctor install takes %s", t, strings.Join(installTargets, ", "))
		}
	}
	// iOS needs everything macOS does.
	if slices.Contains(want, "ios") {
		want = slices.DeleteFunc(want, func(t string) bool { return t == "macos" })
	}
	t, _ := terminal()
	in := &toolSetup{yes: yes, term: t}
	var failed []string
	for _, target := range want {
		fmt.Printf("\n%s\n", t.Bold("Setting up "+target))
		var err error
		switch target {
		case "android":
			err = in.android()
		case "linux":
			err = in.linux()
		case "windows":
			err = in.windows()
		case "macos":
			err = in.apple(false)
		case "ios":
			err = in.apple(true)
		}
		if err != nil {
			if errors.Is(err, prompt.ErrCanceled) {
				return err
			}
			fmt.Fprintf(os.Stderr, "  %s: %v\n", target, err)
			failed = append(failed, target)
		}
	}
	fmt.Println()
	if len(failed) > 0 {
		return fmt.Errorf("%s not set up; giode doctor shows what's still missing", strings.Join(failed, ", "))
	}
	fmt.Println("Done. giode doctor checks the result.")
	return nil
}

// confirm asks before installing, unless -y was given.
func (in *toolSetup) confirm(question string) (bool, error) {
	if in.yes {
		return true, nil
	}
	return in.term.Confirm(question, true)
}

// run runs a command on the terminal, showing it first.
func (in *toolSetup) run(stdin io.Reader, env []string, name string, args ...string) error {
	fmt.Printf("  + %s\n", strings.Join(append([]string{name}, args...), " "))
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if stdin != nil {
		cmd.Stdin = stdin
	}
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// runAll asks once, then runs the commands in turn.
func (in *toolSetup) runAll(what string, cmds [][]string) error {
	fmt.Printf("  %s:\n", what)
	for _, c := range cmds {
		fmt.Printf("      %s\n", strings.Join(c, " "))
	}
	ok, err := in.confirm("Run these commands?")
	if err != nil || !ok {
		if err == nil {
			err = errors.New("skipped")
		}
		return err
	}
	for _, c := range cmds {
		if err := in.run(nil, nil, c[0], c[1:]...); err != nil {
			return err
		}
	}
	return nil
}

// asRoot prefixes a command with sudo unless giode runs as root.
func asRoot(args ...string) ([]string, error) {
	if os.Geteuid() == 0 {
		return args, nil
	}
	if _, err := exec.LookPath("sudo"); err != nil {
		return nil, fmt.Errorf("installing system packages needs root, and sudo isn't installed: run as root: %s", strings.Join(args, " "))
	}
	return append([]string{"sudo"}, args...), nil
}

// android sets up a JDK and the Android SDK.
func (in *toolSetup) android() error {
	sdk := androidHome()
	if sdk == "" {
		sdk = defaultAndroidHome()
	}
	fmt.Printf("  Android SDK: %s\n", sdk)
	javaHome, err := in.jdk(sdk)
	if err != nil {
		return err
	}
	tool, err := in.sdkTool(sdk)
	if err != nil {
		return err
	}
	var missing []string
	for _, p := range []struct{ glob, pkg string }{
		{filepath.Join("platform-tools", "adb"+exe()), androidPlatTools},
		{filepath.Join("build-tools", "*", "aapt2"+exe()), androidBuildTools},
		{filepath.Join("platforms", "android-*", "android.jar"), androidPlatform},
		{filepath.Join("ndk", "*", "source.properties"), androidNDK},
	} {
		if m, _ := filepath.Glob(filepath.Join(sdk, p.glob)); len(m) == 0 {
			missing = append(missing, p.pkg)
		}
	}
	if len(missing) == 0 {
		fmt.Println("  ✓ platform tools, build tools, platform and NDK are installed")
	} else {
		fmt.Printf("  The Android SDK packages to install: %s\n", strings.Join(missing, ", "))
		if ok, err := in.confirm("Download and install them?"); err != nil || !ok {
			if err == nil {
				err = errors.New("skipped")
			}
			return err
		}
		if filepath.Base(tool) == "android"+exe() {
			// The Android CLI shows the SDK's terms itself and needs
			// no JDK: it carries its own runtime. Metrics stay off for
			// a tool giode runs on the user's behalf.
			args := append([]string{"--no-metrics", "--sdk=" + sdk, "sdk", "install"}, missing...)
			if err := in.run(nil, nil, tool, args...); err != nil {
				return err
			}
		} else if err := in.sdkmanager(tool, sdk, javaHome, missing); err != nil {
			return err
		}
	}
	if os.Getenv("ANDROID_HOME") == "" && os.Getenv("ANDROID_SDK_ROOT") == "" && sdk != defaultAndroidHome() {
		fmt.Printf("  Set ANDROID_HOME=%s so giode finds the SDK.\n", sdk)
	}
	return nil
}

// jdk returns a JDK's home folder: the one installed, if it's recent
// enough, or one giode downloads into the SDK folder.
func (in *toolSetup) jdk(sdk string) (string, error) {
	if home := findJDK(sdk); home != "" {
		v := jdkVersion(home)
		if v == 0 || v >= jdkMajor {
			fmt.Printf("  ✓ JDK: %s\n", home)
			return home, nil
		}
		fmt.Printf("  The JDK in %s is version %d; Android's tools need %d or later.\n", home, v, jdkMajor)
	}
	dir := filepath.Join(sdk, managedJDK)
	a, err := toolinstall.JDK(jdkMajor, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", fmt.Errorf("no JDK is installed and none could be found to download (%w): install a JDK %d or later from https://adoptium.net", err, jdkMajor)
	}
	fmt.Printf("  No JDK %d or later is installed. giode can download Temurin %s into %s.\n", jdkMajor, a.Version, dir)
	if ok, err := in.confirm("Download it?"); err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("a JDK %d or later is needed: https://adoptium.net", jdkMajor)
		}
		return "", err
	}
	if err := downloadAndExtract(a, dir); err != nil {
		return "", err
	}
	home := jdkHomeIn(dir)
	fmt.Printf("  ✓ JDK: %s (giode uses it when JAVA_HOME isn't set)\n", home)
	return home, nil
}

// sdkTool returns the SDK's package installer: the Android CLI
// (cmdline-tools 24 and later), else an older command-line tools'
// sdkmanager. With neither, it downloads the latest command-line tools
// into sdk/cmdline-tools/latest.
func (in *toolSetup) sdkTool(sdk string) (string, error) {
	if p := findSDKTool(sdk, "android"+exe()); p != "" {
		return p, nil
	}
	old := findSDKTool(sdk, "sdkmanager"+batOnWindows())
	dir := filepath.Join(sdk, "cmdline-tools", "latest")
	if old != "" && strings.HasPrefix(old, dir+string(filepath.Separator)) {
		// Android Studio's "latest" is an older release: keep using
		// it rather than replace what Studio manages.
		return old, nil
	}
	a, err := toolinstall.CmdlineTools(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		if old != "" {
			return old, nil
		}
		return "", err
	}
	if fileExists(dir) {
		if old != "" {
			return old, nil
		}
		return "", fmt.Errorf("%s has neither the android command nor sdkmanager: remove the folder and run giode doctor install android again", dir)
	}
	fmt.Printf("  The Android SDK command-line tools (the android command) aren't installed: version %s goes into %s.\n", a.Version, dir)
	if ok, err := in.confirm("Download them?"); err != nil || !ok {
		if err == nil {
			err = errors.New("skipped")
		}
		return "", err
	}
	if err := downloadAndExtract(a, dir); err != nil {
		return "", err
	}
	if p := findSDKTool(sdk, "android"+exe()); p != "" {
		return p, nil
	}
	if p := findSDKTool(sdk, "sdkmanager"+batOnWindows()); p != "" {
		return p, nil
	}
	return "", fmt.Errorf("the command-line tools have no android command in %s", filepath.Join(dir, "bin"))
}

// sdkmanager installs packages with an older command-line tools'
// sdkmanager, which needs a JDK and its licenses accepted first.
func (in *toolSetup) sdkmanager(tool, sdk, javaHome string, pkgs []string) error {
	env := []string{"JAVA_HOME=" + javaHome, "PATH=" + filepath.Join(javaHome, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"), "ANDROID_HOME=" + sdk}
	// -y accepts the licenses; otherwise sdkmanager shows them.
	var stdin io.Reader
	if in.yes {
		stdin = strings.NewReader(strings.Repeat("y\n", 100))
	}
	if err := in.run(stdin, env, tool, "--sdk_root="+sdk, "--licenses"); err != nil {
		return err
	}
	// A package file rather than arguments: Windows' sdkmanager.bat
	// would split "platforms;android-35" at the semicolon.
	list, err := os.CreateTemp("", "giode-sdk-packages-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(list.Name())
	for _, p := range pkgs {
		fmt.Fprintln(list, strings.ReplaceAll(p, "/", ";"))
	}
	if err := list.Close(); err != nil {
		return err
	}
	return in.run(nil, env, tool, "--sdk_root="+sdk, "--package_file="+list.Name())
}

func batOnWindows() string {
	if runtime.GOOS == "windows" {
		return ".bat"
	}
	return ""
}

// downloadAndExtract unpacks an archive's single top folder into dir,
// through a temporary folder next to it.
func downloadAndExtract(a toolinstall.Archive, dir string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	name := filepath.Base(strings.SplitN(a.URL, "?", 2)[0])
	archive := filepath.Join(parent, "."+name)
	if err := toolinstall.Download(a.URL, archive, a.Sum, os.Stdout); err != nil {
		return err
	}
	defer os.Remove(archive)
	tmp := dir + ".partial"
	os.RemoveAll(tmp)
	if err := toolinstall.Extract(archive, tmp, 1); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	return nil
}

// findSDKTool returns a command-line tools program (android,
// sdkmanager) in the SDK, the "latest" tools' first.
func findSDKTool(sdk, name string) string {
	if p := filepath.Join(sdk, "cmdline-tools", "latest", "bin", name); fileExists(p) {
		return p
	}
	m, _ := filepath.Glob(filepath.Join(sdk, "cmdline-tools", "*", "bin", name))
	slices.Sort(m)
	if len(m) > 0 {
		return m[len(m)-1]
	}
	return ""
}

// findJDK returns the home folder of an installed JDK: JAVA_HOME's,
// javac's on PATH, the one giode downloaded, or Android Studio's.
func findJDK(sdk string) string {
	if jh := os.Getenv("JAVA_HOME"); jh != "" && fileExists(filepath.Join(jh, "bin", "javac"+exe())) {
		return jh
	}
	if home := pathJDK(); home != "" {
		return home
	}
	var candidates []string
	if sdk != "" {
		candidates = append(candidates, jdkHomeIn(filepath.Join(sdk, managedJDK)))
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates, "/Applications/Android Studio.app/Contents/jbr/Contents/Home")
	case "windows":
		candidates = append(candidates, filepath.Join(os.Getenv("ProgramFiles"), "Android", "Android Studio", "jbr"))
	default:
		candidates = append(candidates, "/opt/android-studio/jbr", filepath.Join(home, "android-studio", "jbr"),
			"/usr/local/android-studio/jbr", "/snap/android-studio/current/jbr")
	}
	for _, c := range candidates {
		if fileExists(filepath.Join(c, "bin", "javac"+exe())) {
			return c
		}
	}
	return ""
}

// pathJDK returns the home folder of the JDK whose javac is on PATH, or
// "". macOS's /usr/bin/javac is there even without Java: it stands for
// the JDK java_home reports, if any.
func pathJDK() string {
	p, err := exec.LookPath("javac")
	if err != nil {
		return ""
	}
	if runtime.GOOS == "darwin" && p == "/usr/bin/javac" {
		home, err := output("/usr/libexec/java_home")
		if err != nil || !fileExists(filepath.Join(home, "bin", "javac")) {
			return ""
		}
		return home
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Dir(filepath.Dir(p))
}

// jdkHomeIn is the JDK's home in an unpacked Temurin archive: macOS's
// keep it in Contents/Home.
func jdkHomeIn(dir string) string {
	if h := filepath.Join(dir, "Contents", "Home"); fileExists(filepath.Join(h, "bin")) {
		return h
	}
	return dir
}

// jdkVersion reads a JDK's major version from its release file, or 0.
func jdkVersion(home string) int {
	b, err := os.ReadFile(filepath.Join(home, "release"))
	if err != nil {
		return 0
	}
	for l := range strings.SplitSeq(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "JAVA_VERSION="); ok {
			v = strings.Trim(strings.TrimSpace(v), `"`)
			v = strings.TrimPrefix(v, "1.") // 1.8.0_402 is 8
			parts := strings.FieldsFunc(v, func(r rune) bool { return r == '.' || r == '_' || r == '+' || r == '-' })
			if len(parts) == 0 {
				return 0
			}
			n, _ := strconv.Atoi(parts[0])
			return n
		}
	}
	return 0
}

// useFoundJDK points JAVA_HOME and PATH at a JDK giode downloaded or
// Android Studio's, when neither JAVA_HOME nor PATH has one, for gogio,
// keytool and bundletool.
func useFoundJDK() {
	if os.Getenv("JAVA_HOME") != "" {
		return
	}
	if pathJDK() != "" {
		return
	}
	home := findJDK(androidHome())
	if home == "" {
		return
	}
	os.Setenv("JAVA_HOME", home)
	os.Setenv("PATH", filepath.Join(home, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// linuxPackages are Gio's build dependencies in each package manager.
var linuxPackages = []struct {
	tool    string
	install []string
	pkgs    []string
}{
	{"apt-get", []string{"apt-get", "install", "-y"}, []string{"gcc", "pkg-config", "libwayland-dev", "libx11-dev", "libx11-xcb-dev",
		"libxkbcommon-x11-dev", "libgles-dev", "libegl-dev", "libffi-dev", "libxcursor-dev", "libxfixes-dev", "libvulkan-dev"}},
	{"dnf", []string{"dnf", "install", "-y"}, []string{"gcc", "pkgconf-pkg-config", "wayland-devel", "libX11-devel", "libxkbcommon-x11-devel",
		"mesa-libGLES-devel", "mesa-libEGL-devel", "libXcursor-devel", "libXfixes-devel", "vulkan-headers"}},
	{"pacman", []string{"pacman", "-S", "--needed", "--noconfirm"}, []string{"gcc", "pkgconf", "wayland", "libx11", "libxkbcommon-x11",
		"libxcursor", "libxfixes", "mesa", "vulkan-headers"}},
	{"zypper", []string{"zypper", "install", "-y"}, []string{"gcc", "pkg-config", "wayland-devel", "libX11-devel", "libxkbcommon-x11-devel",
		"Mesa-libGLESv2-devel", "Mesa-libEGL-devel", "libXcursor-devel", "libXfixes-devel", "vulkan-devel"}},
	{"apk", []string{"apk", "add"}, []string{"gcc", "musl-dev", "pkgconf", "wayland-dev", "libx11-dev", "libxkbcommon-dev",
		"libxcursor-dev", "libxfixes-dev", "mesa-dev", "vulkan-headers"}},
}

// linux installs Gio's system libraries with the package manager.
func (in *toolSetup) linux() error {
	if runtime.GOOS != "linux" {
		return errors.New("Linux apps are built on Linux: run giode doctor install linux there")
	}
	if c := checkLinuxLibs(); c.ok {
		fmt.Println("  ✓ Gio's system libraries are installed")
		return nil
	}
	for _, pm := range linuxPackages {
		if _, err := exec.LookPath(pm.tool); err != nil {
			continue
		}
		var cmds [][]string
		if pm.tool == "apt-get" {
			update, err := asRoot("apt-get", "update")
			if err != nil {
				return err
			}
			cmds = append(cmds, update)
		}
		install, err := asRoot(append(slices.Clone(pm.install), pm.pkgs...)...)
		if err != nil {
			return err
		}
		return in.runAll("Gio's system libraries install with", append(cmds, install))
	}
	return errors.New("no known package manager (apt, dnf, pacman, zypper, apk) was found: see https://gioui.org/doc/install/linux for the libraries")
}

// windows installs NSIS and the code signing tool, for Windows
// installers; Windows builds themselves need only Go.
func (in *toolSetup) windows() error {
	fmt.Println("  Windows apps build with Go alone; installers need NSIS, and signing osslsigncode (signtool on Windows).")
	checks := checkWindowsPackaging()
	if checks[0].ok && checks[1].ok {
		fmt.Println("  ✓ NSIS and the signing tool are installed")
		return nil
	}
	var pkgs []string
	switch runtime.GOOS {
	case "windows":
		if checks[0].ok {
			fmt.Printf("  signtool comes with the Windows SDK: %s\n", checks[1].fix)
			return nil
		}
		if _, err := exec.LookPath("winget"); err != nil {
			return errors.New("winget isn't installed: install NSIS from https://nsis.sourceforge.io")
		}
		if err := in.runAll("NSIS installs with", [][]string{{"winget", "install", "--id", "NSIS.NSIS", "-e"}}); err != nil {
			return err
		}
		if !checks[1].ok {
			fmt.Printf("  signtool comes with the Windows SDK: %s\n", checks[1].fix)
		}
		return nil
	case "darwin":
		if _, err := exec.LookPath("brew"); err != nil {
			return errors.New("Homebrew isn't installed (https://brew.sh): it installs makensis and osslsigncode")
		}
		if !checks[0].ok {
			pkgs = append(pkgs, "makensis")
		}
		if !checks[1].ok {
			pkgs = append(pkgs, "osslsigncode")
		}
		return in.runAll("They install with", [][]string{append([]string{"brew", "install"}, pkgs...)})
	}
	var install []string
	switch {
	case hasTool("apt-get"):
		install, pkgs = []string{"apt-get", "install", "-y"}, []string{"nsis", "osslsigncode"}
	case hasTool("dnf"):
		install, pkgs = []string{"dnf", "install", "-y"}, []string{"mingw32-nsis", "osslsigncode"}
	default:
		return fmt.Errorf("install them with the system's package manager:\n      %s\n      %s", checks[0].fix, checks[1].fix)
	}
	if checks[0].ok {
		pkgs = pkgs[1:]
	} else if checks[1].ok {
		pkgs = pkgs[:1]
	}
	cmd, err := asRoot(append(install, pkgs...)...)
	if err != nil {
		return err
	}
	return in.runAll("They install with", [][]string{cmd})
}

func hasTool(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// apple sets up Xcode, and with ios the iOS simulator runtime.
func (in *toolSetup) apple(ios bool) error {
	if runtime.GOOS != "darwin" {
		return errors.New("iOS and macOS apps are built on a Mac with Xcode")
	}
	if _, err := output("xcodebuild", "-version"); err != nil {
		const xcode = "/Applications/Xcode.app"
		if !fileExists(xcode) {
			if _, err := output("xcode-select", "-p"); err != nil {
				if err := in.runAll("Xcode's command-line tools install with", [][]string{{"xcode-select", "--install"}}); err != nil {
					return err
				}
			}
			fmt.Println("  Xcode comes from the App Store; giode can't install it.")
			if ok, _ := in.confirm("Open Xcode's App Store page?"); ok {
				_ = in.run(nil, nil, "open", "macappstore://apps.apple.com/app/id497799835")
			}
			return errors.New("install Xcode, open it once, then run giode doctor install again")
		}
		// Installed but not selected, or its license not accepted.
		sel, err := asRoot("xcode-select", "-s", xcode+"/Contents/Developer")
		if err != nil {
			return err
		}
		lic, _ := asRoot("xcodebuild", "-license", "accept")
		if err := in.runAll("Xcode is installed but not set up; that's done with", [][]string{sel, lic, {"xcodebuild", "-runFirstLaunch"}}); err != nil {
			return err
		}
	}
	fmt.Println("  ✓ Xcode")
	if !ios {
		return nil
	}
	if out, err := output("xcrun", "simctl", "list", "runtimes"); err == nil && strings.Contains(out, "iOS") {
		fmt.Println("  ✓ iOS simulator runtime")
		return nil
	}
	return in.runAll("The iOS simulator runtime downloads with", [][]string{{"xcodebuild", "-downloadPlatform", "iOS"}})
}

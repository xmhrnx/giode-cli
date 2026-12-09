package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/xmhrnx/giode-cli/internal/config"
)

func TestAddTag(t *testing.T) {
	for _, c := range []struct{ tags, tag, want string }{
		{"", "giode_gio", "giode_gio"},
		{"foo bar", "giode_gio", "foo,bar,giode_gio"},
		{"foo,giode_gio", "giode_gio", "foo,giode_gio"},
	} {
		if got := addTag(c.tags, c.tag); got != c.want {
			t.Errorf("addTag(%q, %q) = %q", c.tags, c.tag, got)
		}
	}
}

var placeholder = regexp.MustCompile(`\{\{[A-Z_]+\}\}`)

func TestWorkflowSetup(t *testing.T) {
	plain := workflow(&config.Config{})
	if placeholder.MatchString(plain) || strings.Contains(plain, "msys2") || !strings.Contains(plain, "giode build $win -arch amd64 windows-installer msix") {
		t.Errorf("default workflow:\n%s", plain)
	}
	c := &config.Config{CI: config.CI{WindowsMSYS2: true, Setup: config.CISetup{
		MacOS: "brew install mpv", Linux: "sudo apt-get install -y libmpv-dev", Windows: "pacman -S --noconfirm mingw-w64-x86_64-mpv"}}}
	wf := workflow(c)
	for _, w := range []string{"brew install mpv", "libmpv-dev", "mingw-w64-x86_64-mpv", "runner: windows-latest", "msystem: MINGW64", "needs: [linux, macos, windows]", "shell: msys2 {0}"} {
		if !strings.Contains(wf, w) {
			t.Errorf("lacks %q", w)
		}
	}
	if placeholder.MatchString(wf) || strings.Count(wf, "windows-installer msix") != 1 {
		t.Errorf("windows built on two runners, or a placeholder is left:\n%s", wf)
	}
	arm := workflow(&config.Config{CI: config.CI{Arch: []string{"amd64", "arm64"}}})
	armMSYS2 := workflow(&config.Config{CI: config.CI{Arch: []string{"amd64", "arm64"}, WindowsMSYS2: true}})
	for _, w := range []string{"runner: ubuntu-24.04-arm", "giode build $win -arch amd64 windows-installer msix", "giode build $win -arch arm64 windows-installer msix", "name: linux-${{ matrix.arch }}"} {
		if !strings.Contains(arm, w) {
			t.Errorf("arm workflow lacks %q", w)
		}
	}
	for _, w := range []string{"runner: windows-11-arm", "msystem: CLANGARM64", "runner: ubuntu-24.04-arm"} {
		if !strings.Contains(armMSYS2, w) {
			t.Errorf("arm msys2 workflow lacks %q", w)
		}
	}
	if py, err := exec.LookPath("python3"); err == nil {
		for _, s := range []string{plain, wf, arm, armMSYS2} {
			cmd := exec.Command(py, "-c", "import sys, yaml; yaml.safe_load(sys.stdin)")
			cmd.Stdin = strings.NewReader(s)
			if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "No module named") {
				t.Errorf("not YAML: %v\n%s", err, out)
			}
		}
	}
}

func TestLdflagsVersion(t *testing.T) {
	c := &config.Config{App: config.App{ID: "com.example.player", Name: "My Player", Version: "1.4.2", Build: 31, Ldflags: "-X main.version={version} -X main.build={build}"}}
	got := desktopLdflags(c, "android")
	for _, w := range []string{"-X main.version=1.4.2", "-X main.build=31", "-X github.com/xmhrnx/giode/v2/app.AppVersion=1.4.2", "-X github.com/xmhrnx/giode/v2/app.buildAppName=TXkgUGxheWVy", "-X github.com/xmhrnx/giode/app.AppVersion=1.4.2", "-X github.com/xmhrnx/giode.AppVersion=1.4.2", "-X github.com/xmhrnx/giode.AppBuild=31", "-X github.com/xmhrnx/giode.AppID=com.example.player", "-X github.com/xmhrnx/giode.buildAppName=TXkgUGxheWVy"} {
		if !strings.Contains(got, w) {
			t.Errorf("ldflags %q lack %q", got, w)
		}
	}
}

func TestJavaSources(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"java/org/x/A.java", "java/org/x/notes.txt", "extra/B.java"} {
		p := filepath.Join(dir, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, nil, 0o644)
	}
	c := &config.Config{Dir: dir, Android: config.Android{Java: []string{"java", "extra/B.java"}}}
	got, err := javaSources(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, "java/org/x/A.java"), filepath.Join(dir, "extra/B.java")}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("sources %q, want %q", got, want)
	}
	c.Android.Java = []string{"missing"}
	if _, err := javaSources(c); err == nil {
		t.Error("a missing android.java directory gave no error")
	}
}

func TestWorkflowPlatformsTriggerTest(t *testing.T) {
	none := ""
	c := &config.Config{
		App: config.App{Platforms: []string{"windows", "android", "ios"}},
		CI:  config.CI{Trigger: "release", Test: &none},
	}
	wf := workflow(c)
	for _, w := range []string{"release:\n    types: [published]", "giode build $apk android aab", "windows-installer msix", "\n  ios:\n", "giode build ios-sim", "needs: [linux, ios]", "tag_name: ${{ github.ref_name }}"} {
		if !strings.Contains(wf, w) {
			t.Errorf("lacks %q", w)
		}
	}
	for _, w := range []string{"giode build web", "giode build deb rpm", "\n  macos:", "\n  test:", "push:\n    tags", "generate_release_notes"} {
		if strings.Contains(wf, w) {
			t.Errorf("has %q", w)
		}
	}

	def := workflow(&config.Config{App: config.App{Platforms: []string{"linux", "macos"}}})
	for _, w := range []string{"\n  test:\n    runs-on: ubuntu-latest\n    timeout-minutes: 60", "giode test ./...", "needs: test", "giode build deb rpm", "needs: [linux, macos]", "push:\n    tags: [\"v*\"]"} {
		if !strings.Contains(def, w) {
			t.Errorf("default lacks %q", w)
		}
	}
	for _, w := range []string{"giode build web", "android aab", "windows-installer", "\n  ios:"} {
		if strings.Contains(def, w) {
			t.Errorf("linux and macOS only, but has %q", w)
		}
	}
	if py, err := exec.LookPath("python3"); err == nil {
		for _, s := range []string{wf, def} {
			cmd := exec.Command(py, "-c", "import sys, yaml; yaml.safe_load(sys.stdin)")
			cmd.Stdin = strings.NewReader(s)
			if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "No module named") {
				t.Errorf("not YAML: %v\n%s\n%s", err, out, s)
			}
		}
	}
}

func TestWorkflowBuildAndDispatch(t *testing.T) {
	tag := workflow(&config.Config{})
	if !strings.Contains(tag, "workflow_dispatch:") || !strings.Contains(tag, "GIODE_BUILD: ${{ github.run_number }}") {
		t.Error("the default workflow lacks workflow_dispatch or the run-number build")
	}
	off := false
	rel := workflow(&config.Config{CI: config.CI{Trigger: "release", Build: "tag"}})
	if strings.Contains(rel, "workflow_dispatch") || strings.Contains(rel, "GIODE_BUILD") {
		t.Errorf("release trigger with build = tag:\n%s", rel)
	}
	on := true
	if !strings.Contains(workflow(&config.Config{CI: config.CI{Trigger: "release", Dispatch: &on}}), "workflow_dispatch:") {
		t.Error("dispatch = true didn't add workflow_dispatch")
	}
	if strings.Contains(workflow(&config.Config{CI: config.CI{Dispatch: &off}}), "workflow_dispatch") {
		t.Error("dispatch = false kept workflow_dispatch")
	}
	if py, err := exec.LookPath("python3"); err == nil {
		cmd := exec.Command(py, "-c", "import sys, yaml; yaml.safe_load(sys.stdin)")
		cmd.Stdin = strings.NewReader(rel)
		if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "No module named") {
			t.Errorf("not YAML: %v\n%s", err, out)
		}
	}
}

func TestLdflagsLegacyGiodePath(t *testing.T) {
	c := &config.Config{App: config.App{ID: "com.example.player", Version: "1.0.0", Build: 3}}
	got := desktopLdflags(c, "linux")
	for _, w := range []string{"-X github.com/xmhrnx/giode/app.AppVersion=1.0.0", "-X github.com/xmhrnx/giode.AppVersion=1.0.0", "-X github.com/mehran9675/giode.AppVersion=1.0.0", "-X github.com/mehran9675/giode.AppID=com.example.player"} {
		if !strings.Contains(got, w) {
			t.Errorf("ldflags %q lack %q", got, w)
		}
	}
	// Other packages' settings aren't repeated.
	if got := strings.Join(withLegacyGiodePath([]string{"-X", "main.version=1", "-X", "github.com/xmhrnx/giode-cli.x=1"}), " "); strings.Contains(got, "mehran9675") {
		t.Errorf("repeated a non-giode setting: %s", got)
	}
}

func TestMoveGiodeImports(t *testing.T) {
	dir := t.TempDir()
	src := "package main\n\nimport (\n\t\"github.com/mehran9675/giode\"\n\t\"github.com/xmhrnx/giode/ui/styles\"\n\t\"github.com/xmhrnx/giode/camera\"\n\t\"github.com/xmhrnx/giode/v2/media/video\"\n\t\"github.com/mehran9675/giodex\"\n)\n"
	os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644)
	os.MkdirAll(filepath.Join(dir, "vendor"), 0o755)
	os.WriteFile(filepath.Join(dir, "vendor", "v.go"), []byte(src), 0o644)
	n, err := moveGiodeImports(dir)
	if err != nil || n != 1 {
		t.Fatalf("moved %d files, err %v; want 1", n, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "main.go"))
	want := "package main\n\nimport (\n\t\"github.com/xmhrnx/giode/v2\"\n\t\"github.com/xmhrnx/giode/v2/ui/styles\"\n\t\"github.com/xmhrnx/giode/v2/media/camera\"\n\t\"github.com/xmhrnx/giode/v2/media/video\"\n\t\"github.com/mehran9675/giodex\"\n)\n"
	if string(b) != want {
		t.Errorf("got:\n%s", b)
	}
	// Already on v2: nothing to do.
	if n, err := moveGiodeImports(dir); err != nil || n != 0 {
		t.Errorf("second pass moved %d files, err %v", n, err)
	}
}

func TestMoveGiodeModFile(t *testing.T) {
	dir := t.TempDir()
	gomod := "module example.com/notes\n\ngo 1.26\n\nrequire github.com/xmhrnx/giode v0.1.40\n\nreplace github.com/xmhrnx/giode => ../giode\n\nreplace github.com/mehran9675/giode => github.com/someone/giode v0.1.0\n"
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644)
	if got := projectGiodeModule(dir); got != "github.com/xmhrnx/giode" {
		t.Errorf("project's giode: %s", got)
	}
	moved, err := moveGiodeModFile(dir)
	if err != nil || !moved {
		t.Fatalf("moved %v, err %v", moved, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "go.mod"))
	if !strings.Contains(string(b), "replace github.com/xmhrnx/giode/v2 => ../giode") || strings.Contains(string(b), "github.com/xmhrnx/giode =>") {
		t.Errorf("local replace not moved:\n%s", b)
	}
	if strings.Contains(string(b), "github.com/xmhrnx/giode v0.1.40") {
		t.Errorf("the legacy requirement is left:\n%s", b)
	}
	if !strings.Contains(string(b), "github.com/mehran9675/giode => github.com/someone/giode v0.1.0") {
		t.Errorf("a replace with a module version was touched:\n%s", b)
	}
	if moved, _ := moveGiodeModFile(dir); moved {
		t.Error("moved again")
	}
	if got := projectGiodeModule(t.TempDir()); got != giodeModule {
		t.Errorf("no go.mod: %s", got)
	}
}

func TestBuildableTargets(t *testing.T) {
	c := &config.Config{App: config.App{Platforms: []string{"web", "windows"}}}
	targets, skipped := buildableTargets(c)
	for _, tg := range targets {
		if p := targetPlatform(tg); p != "web" && p != "windows" {
			t.Errorf("%s isn't for app.platforms", tg)
		}
	}
	if !contains(targets, "web") || !contains(targets, "windows") {
		t.Errorf("targets = %v", targets)
	}
	if !contains(skipped, "msix (set windows.msix.publisher)") {
		t.Errorf("skipped = %v", skipped)
	}
	got := groupSkipped([]string{"android (no SDK)", "aab (no SDK)", "ios (needs macOS)"})
	if len(got) != 2 || got[0] != "android, aab: no SDK" || got[1] != "ios: needs macOS" {
		t.Errorf("groupSkipped = %v", got)
	}
	ts, _ := expandTargets(c, []string{"web", "all", "wasm"})
	if ts[0] != "web" || strings.Count(strings.Join(ts, ","), "web") != 1 {
		t.Errorf("expandTargets = %v", ts)
	}
}

// A command's output reaches its error when nothing else took it, and a
// notary password never does.
func TestRunShowsOutput(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	err := run(exec.Command("sh", "-c", "echo 'hdiutil: create failed - Resource busy' >&2; exit 1", "sh", "--password", "hunter2"))
	if err == nil {
		t.Fatal("no error")
	}
	if msg := err.Error(); !strings.Contains(msg, "Resource busy") || strings.Contains(msg, "hunter2") {
		t.Errorf("error %q: want the command's output and no password", msg)
	}
}

// With app.share_target, the iOS job decodes the share extension's
// profile too, and builds for a device only when both profiles are there.
func TestWorkflowShareTarget(t *testing.T) {
	plain := workflow(&config.Config{App: config.App{Platforms: []string{"ios"}}})
	if strings.Contains(plain, "IOS_SHARE_PROFILE_BASE64") || !strings.Contains(plain, `if [ -n "$GIODE_IOS_PROFILE" ]; then giode build ios; else giode build ios-sim; fi`) {
		t.Errorf("without share_target:\n%s", plain)
	}
	wf := workflow(&config.Config{App: config.App{Platforms: []string{"ios"}, ShareTarget: true}})
	for _, w := range []string{
		"timeout-minutes: 60",
		"IOS_SHARE_PROFILE_BASE64: ${{ secrets.IOS_SHARE_PROFILE_BASE64 }}",
		`echo "$IOS_SHARE_PROFILE_BASE64" | base64 -d > "$RUNNER_TEMP/share.mobileprovision"`,
		`echo "GIODE_IOS_SHARE_PROFILE=$RUNNER_TEMP/share.mobileprovision" >> "$GITHUB_ENV"`,
		`if [ -n "$GIODE_IOS_PROFILE" ] && [ -n "$GIODE_IOS_SHARE_PROFILE" ]; then`,
		"giode build ios-sim",
	} {
		if !strings.Contains(wf, w) {
			t.Errorf("share_target workflow lacks %q", w)
		}
	}
	if placeholder.MatchString(wf) {
		t.Errorf("a placeholder is left:\n%s", wf)
	}
	if py, err := exec.LookPath("python3"); err == nil {
		for _, s := range []string{plain, wf} {
			cmd := exec.Command(py, "-c", "import sys, yaml; yaml.safe_load(sys.stdin)")
			cmd.Stdin = strings.NewReader(s)
			if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "No module named") {
				t.Errorf("invalid YAML: %v\n%s", err, out)
			}
		}
	}
}

// linux.snap.name adds a snap job, uploading to the Snap Store on a
// release when the repository has the credentials.
func TestWorkflowSnap(t *testing.T) {
	plain := workflow(&config.Config{App: config.App{Platforms: []string{"linux"}}})
	if strings.Contains(plain, "snapcraft") {
		t.Error("a snap job without linux.snap.name")
	}
	c := &config.Config{App: config.App{Platforms: []string{"linux"}}}
	c.Linux.Snap.Name = "easysend"
	wf := workflow(c)
	for _, w := range []string{
		"\n  snap:\n",
		"SNAPCRAFT_STORE_CREDENTIALS: ${{ secrets.SNAPCRAFT_STORE_CREDENTIALS }}",
		"run: giode build -arch ${{ matrix.arch }} snap",
		"sudo snapcraft pack --destructive-mode",
		"if: github.ref_type == 'tag' && env.SNAPCRAFT_STORE_CREDENTIALS != ''",
		"uses: snapcore/action-publish@v1",
		"release: stable",
		"needs: [linux, snap]",
		"runner: ubuntu-24.04\n    runs-on: ${{ matrix.runner }}",
		"timeout-minutes: 120",
		"if: ${{ !cancelled() && github.ref_type == 'tag' && needs.linux.result == 'success' }}",
	} {
		if !strings.Contains(wf, w) {
			t.Errorf("snap workflow lacks %q", w)
		}
	}
	if placeholder.MatchString(wf) {
		t.Errorf("a placeholder is left:\n%s", wf)
	}
	if py, err := exec.LookPath("python3"); err == nil {
		cmd := exec.Command(py, "-c", "import sys, yaml; yaml.safe_load(sys.stdin)")
		cmd.Stdin = strings.NewReader(wf)
		if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "No module named") {
			t.Errorf("invalid YAML: %v\n%s", err, out)
		}
	}
}

func TestFindInstallerIdentity(t *testing.T) {
	list := `  1) 1A2B "Apple Distribution: Mehran Z (ABCDE12345)"
  2) 3C4D "3rd Party Mac Developer Installer: Mehran Z (ABCDE12345)"
     2 valid identities found`
	if got := findInstallerIdentity(list); got != "3rd Party Mac Developer Installer: Mehran Z (ABCDE12345)" {
		t.Errorf("got %q", got)
	}
	if got := findInstallerIdentity(`  1) 1A2B "Apple Distribution: X (T)"`); got != "" {
		t.Errorf("found %q among no installer identities", got)
	}
}

// macos.store adds the Mac App Store build to the macOS job, with its
// certificates and profile from secrets, the .pkg uploaded beside the
// .dmg.
func TestWorkflowMAS(t *testing.T) {
	plain := workflow(&config.Config{App: config.App{Platforms: []string{"macos"}}})
	if strings.Contains(plain, "giode build mas") {
		t.Error("a Mac App Store build without macos.store")
	}
	c := &config.Config{App: config.App{Platforms: []string{"macos"}}}
	c.MacOS.Store.Entitlements = []string{"network.client"}
	wf := workflow(c)
	for _, w := range []string{
		"MACOS_STORE_CERT_BASE64: ${{ secrets.MACOS_STORE_CERT_BASE64 }}",
		"MACOS_INSTALLER_CERT_BASE64: ${{ secrets.MACOS_INSTALLER_CERT_BASE64 }}",
		"MACOS_PROFILE_BASE64: ${{ secrets.MACOS_PROFILE_BASE64 }}",
		`echo "GIODE_MACOS_STORE_PROFILE=$RUNNER_TEMP/store.provisionprofile" >> "$GITHUB_ENV"`,
		"if: env.GIODE_MACOS_STORE_PROFILE != ''\n        run: giode build mas",
		"dist/macos/appstore/*.pkg",
		"GIODE_NOTARY_ID: ${{ secrets.GIODE_NOTARY_ID }}",
		"GIODE_NOTARY_TEAM_ID: ${{ secrets.GIODE_NOTARY_TEAM_ID }}",
		`-P "$MACOS_STORE_CERT_PASS" -T /usr/bin/codesign -T /usr/bin/productbuild`,
		`-P "$MACOS_INSTALLER_CERT_PASS" -T /usr/bin/codesign -T /usr/bin/productbuild`,
		"runs-on: macos-latest\n    # A hung signing step fails in an hour rather than GitHub's six.\n    timeout-minutes: 60",
	} {
		if !strings.Contains(wf, w) {
			t.Errorf("lacks %q", w)
		}
	}
	if placeholder.MatchString(wf) {
		t.Errorf("a placeholder is left:\n%s", wf)
	}
	if py, err := exec.LookPath("python3"); err == nil {
		cmd := exec.Command(py, "-c", "import sys, yaml; yaml.safe_load(sys.stdin)")
		cmd.Stdin = strings.NewReader(wf)
		if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "No module named") {
			t.Errorf("invalid YAML: %v\n%s", err, out)
		}
	}
}

func TestRewriteMovedGiodeImports(t *testing.T) {
	src := "import (\n\t\"github.com/xmhrnx/giode\"\n\t\"github.com/xmhrnx/giode/ui/components/titlebar\"\n\t\"github.com/mehran9675/giode/system/notification\"\n\t\"github.com/xmhrnx/giode/ui/elements\"\n\t\"github.com/xmhrnx/giode/internal/x\"\n\t\"github.com/xmhrnx/giode-cli/y\"\n)\n"
	want := "import (\n\t\"github.com/xmhrnx/giode/v2\"\n\t\"github.com/xmhrnx/giode/v2/ui/components/titlebar\"\n\t\"github.com/xmhrnx/giode/v2/system/notification\"\n\t\"github.com/xmhrnx/giode/v2/ui/elements\"\n\t\"github.com/xmhrnx/giode/v2/internal/x\"\n\t\"github.com/xmhrnx/giode-cli/y\"\n)\n"
	if got := rewriteGiodeImports(src); got != want {
		t.Errorf("got:\n%s", got)
	}
}

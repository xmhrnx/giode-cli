// Command giode creates, builds and runs giode apps on desktop, mobile
// and the web.
//
//	giode new notes             # a new project from a template
//	giode run                   # run on this computer
//	giode run android           # build, install and run on a device
//	giode build android windows # packages in dist/
//	giode doctor                # check the toolchains
//	giode doctor install android # set up the Android SDK and a JDK
//
// Builds read giode.toml, the project file, for the app's name, ID,
// version, icon and platform settings - including the Android manifest
// and Info.plist entries gogio can't add.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"time"
)

// subcommand is a giode command.
type subcommand struct {
	name    string
	summary string
	usage   string
	run     func(args []string) error
}

var commands []subcommand

func init() {
	commands = []subcommand{
		{"new", "create a project from a template", newUsage, cmdNew},
		{"init", "add giode.toml to an existing project", initUsage, cmdInit},
		{"build", "build packages for one or more platforms", buildUsage, cmdBuild},
		{"dev", "watch a desktop app with the visual inspector and profiler", devUsage, cmdDev},
		{"test", "run Go tests with GOX views", testUsage, cmdTest},
		{"run", "build and run on this computer, a device, a simulator or the browser", runUsage, cmdRun},
		{"fmt", "format GOX source files", fmtUsage, cmdFmt},
		{"generate", "turn .gox view files into Go", generateUsage, cmdGenerate},
		{"lsp", "run the language server for .gox files, for editors", lspUsage, cmdLSP},
		{"devices", "list connected Android devices and iOS simulators", devicesUsage, cmdDevices},
		{"doctor", "check (or install) Go, the Android SDK and NDK, Java, Xcode and system libraries", doctorUsage, cmdDoctor},
		{"keystore", "create an Android release keystore", keystoreUsage, cmdKeystore},
		{"cert", "create a self-signed Windows code signing certificate for testing", certUsage, cmdCert},
		{"sign", "sign Windows executables and installers", signUsage, cmdSign},
		{"links", "write the files a website serves for the app's universal links and App Links", linksUsage, cmdLinks},
		{"update-key", "create the key pair that signs update feeds", updateKeyUsage, cmdUpdateKey},
		{"release", "build desktop targets and write a signed update feed", releaseUsage, cmdRelease},
		{"bump", "raise the app's version and build number", bumpUsage, cmdBump},
		{"ci", "write a GitHub Actions workflow that builds and publishes releases", ciUsage, cmdCI},
		{"licenses", "collect the licenses of the app's Go modules for its notices screen", licensesUsage, cmdLicenses},
		{"upgrade", "update the project to the latest giode", upgradeUsage, cmdUpgrade},
		{"manifest", "print the Android manifest and Info.plist additions from giode.toml", manifestUsage, cmdManifest},
		{"installer-script", "print the Windows setup script template, to customize the installer", installerScriptUsage, cmdInstallerScript},
		{"installer-preview", "open the Windows setup program's own window on this computer, to design it", installerPreviewUsage, cmdInstallerPreview},
		{"clean", "remove build output", cleanUsage, cmdClean},
		{"self-update", "update the giode CLI to the latest release", selfUpdateUsage, cmdSelfUpdate},
		{"version", "print the giode CLI version", "giode version", cmdVersion},
	}
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	name, args := os.Args[1], os.Args[2:]
	if name == "help" || name == "-h" || name == "--help" {
		if len(args) > 0 {
			if c, ok := find(args[0]); ok {
				fmt.Println(strings.TrimSpace(c.usage))
				return
			}
		}
		usage()
		return
	}
	c, ok := find(name)
	if !ok {
		fmt.Fprintf(os.Stderr, "giode: unknown command %q\n\n", name)
		usage()
		os.Exit(2)
	}
	useFoundJDK()
	start := time.Now()
	if err := c.run(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if timedCommands[c.name] {
			fmt.Fprintf(os.Stderr, "giode %s: %v%s\n", c.name, err, after(start))
		} else {
			fmt.Fprintf(os.Stderr, "giode %s: %v\n", c.name, err)
		}
		os.Exit(1)
	}
	if timedCommands[c.name] {
		fmt.Printf("Done in %s.\n", since(start))
	}
}

func find(name string) (subcommand, bool) {
	for _, c := range commands {
		if c.name == name {
			return c, true
		}
	}
	return subcommand{}, false
}

func usage() {
	fmt.Fprintln(os.Stderr, "giode creates, builds and runs giode apps.\n\nUsage:\n\n\tgiode <command> [arguments]\n\nCommands:")
	for _, c := range commands {
		fmt.Fprintf(os.Stderr, "\t%-12s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(os.Stderr, "\nRun giode help <command> for a command's options.")
}

// flags returns a flag set for a command that prints its usage text.
func flags(name, usageText string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), strings.TrimSpace(usageText))
		fmt.Fprintln(fs.Output(), "\nOptions:")
		fs.PrintDefaults()
	}
	return fs
}

// parse parses args, allowing flags after positional arguments
// (giode build android -release).
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// version is set by release builds (-ldflags "-X main.version=v0.2.0").
var version string

// currentVersion is the release, or the module version go install
// recorded.
func currentVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}

func cmdVersion(args []string) error {
	fmt.Println("giode", currentVersion())
	return nil
}

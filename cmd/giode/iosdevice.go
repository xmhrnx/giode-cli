package main

import (
	"archive/zip"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/xmhrnx/giode-cli/internal/config"
)

// Running on a connected iPhone or iPad: Xcode's devicectl (Xcode 15
// and later) finds the device, installs the signed app and launches it
// with its output here.

// iosDevice is a device devicectl knows.
type iosDevice struct {
	// ID is devicectl's identifier; UDID the one provisioning profiles
	// list.
	ID, UDID, Name, Model, OS string
	// Connected is set while it's reachable (by cable or the network),
	// paired with this Mac.
	Connected bool
}

func (d iosDevice) String() string {
	s := fmt.Sprintf("%s (%s, iOS %s) %s", d.Name, d.Model, d.OS, d.UDID)
	if !d.Connected {
		s += " - not connected"
	}
	return s
}

// devicectlList is the part of devicectl list devices' JSON giode reads.
type devicectlList struct {
	Result struct {
		Devices []struct {
			Identifier       string `json:"identifier"`
			DeviceProperties struct {
				Name            string `json:"name"`
				OSVersionNumber string `json:"osVersionNumber"`
			} `json:"deviceProperties"`
			HardwareProperties struct {
				UDID          string `json:"udid"`
				Platform      string `json:"platform"`
				MarketingName string `json:"marketingName"`
				ProductType   string `json:"productType"`
				DeviceType    string `json:"deviceType"`
				Reality       string `json:"reality"`
			} `json:"hardwareProperties"`
			ConnectionProperties struct {
				PairingState string `json:"pairingState"`
				TunnelState  string `json:"tunnelState"`
			} `json:"connectionProperties"`
		} `json:"devices"`
	} `json:"result"`
}

// parseIOSDevices reads devicectl list devices --json-output: the
// physical iPhones and iPads.
func parseIOSDevices(b []byte) ([]iosDevice, error) {
	var l devicectlList
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("reading devicectl's device list: %w", err)
	}
	var out []iosDevice
	for _, d := range l.Result.Devices {
		hw := d.HardwareProperties
		if hw.Platform != "iOS" || hw.Reality == "virtual" {
			continue
		}
		model := cmpOr(hw.MarketingName, hw.ProductType, hw.DeviceType)
		cp := d.ConnectionProperties
		out = append(out, iosDevice{
			ID: d.Identifier, UDID: hw.UDID, Name: d.DeviceProperties.Name, Model: model, OS: d.DeviceProperties.OSVersionNumber,
			Connected: cp.PairingState == "paired" && cp.TunnelState != "unavailable",
		})
	}
	return out, nil
}

func cmpOr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// hasDevicectl reports whether this Mac's Xcode has devicectl.
func hasDevicectl() bool {
	return runtime.GOOS == "darwin" && exec.Command("xcrun", "--find", "devicectl").Run() == nil
}

// listIOSDevices asks devicectl for the devices paired with this Mac.
func listIOSDevices() ([]iosDevice, error) {
	tmp, err := os.CreateTemp("", "giode-devices-*.json")
	if err != nil {
		return nil, err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if out, err := exec.Command("xcrun", "devicectl", "list", "devices", "--json-output", tmp.Name()).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("xcrun devicectl list devices: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	b, err := os.ReadFile(tmp.Name())
	if err != nil {
		return nil, err
	}
	return parseIOSDevices(b)
}

// pickIOSDevice is the device want names (its name, UDID or devicectl
// identifier), or the only connected one.
func pickIOSDevice(devs []iosDevice, want string) (iosDevice, error) {
	if want != "" {
		for _, d := range devs {
			if strings.EqualFold(d.Name, want) || strings.EqualFold(d.UDID, want) || strings.EqualFold(d.ID, want) {
				if !d.Connected {
					return d, fmt.Errorf("%s isn't connected: plug it in, unlock it and trust this Mac", d.Name)
				}
				return d, nil
			}
		}
		return iosDevice{}, fmt.Errorf("no iOS device %q among:\n%s", want, deviceList(devs))
	}
	var connected []iosDevice
	for _, d := range devs {
		if d.Connected {
			connected = append(connected, d)
		}
	}
	switch len(connected) {
	case 1:
		return connected[0], nil
	case 0:
		msg := "no iPhone or iPad is connected: plug one in with a cable, unlock it and tap Trust, then turn on Developer Mode (Settings > Privacy & Security)"
		if len(devs) > 0 {
			msg += "; paired devices:\n" + deviceList(devs)
		}
		return iosDevice{}, errors.New(msg)
	}
	return iosDevice{}, fmt.Errorf("several devices are connected; choose one with -device <name or UDID>:\n%s", deviceList(connected))
}

func deviceList(devs []iosDevice) string {
	var b strings.Builder
	for _, d := range devs {
		fmt.Fprintf(&b, "   %s\n", d)
	}
	return strings.TrimRight(b.String(), "\n")
}

// profile is what giode reads from a provisioning profile.
type profile struct {
	Name, AppID string
	TeamIDs     []string
	Devices     []string
	AllDevices  bool
	Expires     time.Time
	Development bool
}

// readProfile decodes a provisioning profile (security cms) and reads
// its plist.
func readProfile(path string) (profile, error) {
	out, err := exec.Command("security", "cms", "-D", "-i", path).Output()
	if err != nil {
		return profile{}, fmt.Errorf("reading the provisioning profile %s: %w", path, err)
	}
	return parseProfilePlist(out)
}

// parseProfilePlist reads a provisioning profile's plist.
func parseProfilePlist(b []byte) (profile, error) {
	root, err := parsePlist(b)
	if err != nil {
		return profile{}, fmt.Errorf("reading the provisioning profile: %w", err)
	}
	d, _ := root.(map[string]any)
	var p profile
	p.Name, _ = d["Name"].(string)
	strs := func(v any) []string {
		var out []string
		if a, ok := v.([]any); ok {
			for _, s := range a {
				if s, ok := s.(string); ok {
					out = append(out, s)
				}
			}
		}
		return out
	}
	p.TeamIDs = strs(d["TeamIdentifier"])
	p.Devices = strs(d["ProvisionedDevices"])
	p.AllDevices, _ = d["ProvisionsAllDevices"].(bool)
	if s, ok := d["ExpirationDate"].(string); ok {
		p.Expires, _ = time.Parse(time.RFC3339, s)
	}
	if ent, ok := d["Entitlements"].(map[string]any); ok {
		p.AppID, _ = ent["application-identifier"].(string)
		p.Development, _ = ent["get-task-allow"].(bool)
	}
	return p, nil
}

// parsePlist reads an XML property list: dicts as maps, arrays as
// slices, strings, dates and data as strings, integers as int64 and
// booleans.
func parsePlist(b []byte) (any, error) {
	dec := xml.NewDecoder(strings.NewReader(string(b)))
	dec.Strict = false
	var value func(start xml.StartElement) (any, error)
	text := func() (string, error) {
		var s strings.Builder
		for {
			t, err := dec.Token()
			if err != nil {
				return "", err
			}
			switch t := t.(type) {
			case xml.CharData:
				s.Write(t)
			case xml.EndElement:
				return strings.TrimSpace(s.String()), nil
			}
		}
	}
	value = func(start xml.StartElement) (any, error) {
		switch start.Name.Local {
		case "dict":
			m := map[string]any{}
			key := ""
			for {
				t, err := dec.Token()
				if err != nil {
					return nil, err
				}
				switch t := t.(type) {
				case xml.StartElement:
					if t.Name.Local == "key" {
						if key, err = text(); err != nil {
							return nil, err
						}
						continue
					}
					v, err := value(t)
					if err != nil {
						return nil, err
					}
					m[key] = v
				case xml.EndElement:
					return m, nil
				}
			}
		case "array":
			var a []any
			for {
				t, err := dec.Token()
				if err != nil {
					return nil, err
				}
				switch t := t.(type) {
				case xml.StartElement:
					v, err := value(t)
					if err != nil {
						return nil, err
					}
					a = append(a, v)
				case xml.EndElement:
					return a, nil
				}
			}
		case "true", "false":
			if err := dec.Skip(); err != nil {
				return nil, err
			}
			return start.Name.Local == "true", nil
		case "integer":
			s, err := text()
			if err != nil {
				return nil, err
			}
			var n int64
			fmt.Sscan(s, &n)
			return n, nil
		default:
			return text()
		}
	}
	for {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if se, ok := t.(xml.StartElement); ok && se.Name.Local != "plist" {
			return value(se)
		}
	}
}

// checkProfileForDevice says what's wrong when the profile can't put
// the app on d.
func checkProfileForDevice(p profile, d iosDevice, appID string) error {
	if !p.Expires.IsZero() && time.Now().After(p.Expires) {
		return fmt.Errorf("the provisioning profile %q expired on %s: download a fresh one from developer.apple.com (Profiles), or let Xcode renew it", p.Name, p.Expires.Format("2 Jan 2006"))
	}
	if p.AppID != "" && !strings.HasSuffix(p.AppID, "."+appID) && !strings.HasSuffix(p.AppID, ".*") {
		return fmt.Errorf("the provisioning profile %q is for %s, not app.id %s", p.Name, p.AppID, appID)
	}
	if p.AllDevices {
		return nil
	}
	if len(p.Devices) == 0 {
		return fmt.Errorf("the provisioning profile %q is an App Store profile, which can't install on a device: use an iOS App Development profile that includes %s (UDID %s)", p.Name, d.Name, d.UDID)
	}
	for _, u := range p.Devices {
		if strings.EqualFold(u, d.UDID) {
			return nil
		}
	}
	return fmt.Errorf("the provisioning profile %q doesn't include %s: add its UDID %s under Devices at developer.apple.com, edit the profile to include it, and download it again", p.Name, d.Name, d.UDID)
}

// unzipApp extracts the .app bundle from an IPA into dir.
func unzipApp(ipa, dir string) (string, error) {
	r, err := zip.OpenReader(ipa)
	if err != nil {
		return "", err
	}
	defer r.Close()
	app := ""
	for _, f := range r.File {
		name := filepath.FromSlash(f.Name)
		if !strings.HasPrefix(name, "Payload"+string(filepath.Separator)) || strings.Contains(name, "..") {
			continue
		}
		dst := filepath.Join(dir, name)
		if rest := strings.TrimPrefix(name, "Payload"+string(filepath.Separator)); app == "" && strings.Contains(rest, ".app") {
			app = filepath.Join(dir, "Payload", rest[:strings.Index(rest, ".app")+4])
		}
		if f.FileInfo().IsDir() {
			os.MkdirAll(dst, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		if f.Mode()&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return "", err
			}
			target, err := io.ReadAll(io.LimitReader(rc, 4096))
			rc.Close()
			if err != nil {
				return "", err
			}
			// Links stay inside the app: one leading out would let a
			// later entry write anywhere through it.
			if !linkInside(dir, dst, string(target)) {
				return "", fmt.Errorf("%s: link %q points outside the app", ipa, f.Name)
			}
			if err := os.Symlink(string(target), dst); err != nil {
				return "", err
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		w, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode().Perm()|0o200)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, err = io.Copy(w, rc)
		rc.Close()
		w.Close()
		if err != nil {
			return "", err
		}
	}
	if app == "" {
		return "", fmt.Errorf("%s holds no app", ipa)
	}
	return app, nil
}

// linkInside reports whether a symlink at p with target link stays
// within dir.
func linkInside(dir, p, link string) bool {
	if link == "" || filepath.IsAbs(link) {
		return false
	}
	rel, err := filepath.Rel(dir, filepath.Join(filepath.Dir(p), link))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// runIOSDevice builds the app for a connected iPhone or iPad, installs
// it and launches it, showing its output.
func runIOSDevice(c *config.Config, want string, o buildOpts, appArgs []string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("running on an iPhone needs a Mac with Xcode")
	}
	if !hasDevicectl() {
		return errors.New("running on an iPhone needs Xcode 15 or later (its devicectl); install the device build with Xcode's Devices window instead")
	}
	if c.IOS.Profile == "" {
		return errors.New("running on an iPhone needs a provisioning profile that includes it: set ios.profile in giode.toml (or $GIODE_IOS_PROFILE) to an iOS App Development profile")
	}
	devs, err := listIOSDevices()
	if err != nil {
		return err
	}
	d, err := pickIOSDevice(devs, want)
	if err != nil {
		return err
	}
	prof, err := readProfile(c.Path(c.IOS.Profile))
	if err != nil {
		return err
	}
	if err := checkProfileForDevice(prof, d, c.App.ID); err != nil {
		return err
	}
	fmt.Printf("Building ios for %s…\n", d.Name)
	start := time.Now()
	o.arch = "arm64"
	ipa, err := buildTarget(c, "ios", o)
	if err != nil {
		return err
	}
	fmt.Printf("Built in %s. Installing on %s…\n", since(start), d.Name)
	tmp, err := os.MkdirTemp("", "giode-ios-run-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	app, err := unzipApp(ipa, tmp)
	if err != nil {
		return err
	}
	installStart := time.Now()
	if out, err := exec.Command("xcrun", "devicectl", "device", "install", "app", "--device", d.ID, app).CombinedOutput(); err != nil {
		return fmt.Errorf("installing on %s: %w\n%s%s", d.Name, err, strings.TrimSpace(string(out)), installHint(string(out)))
	}
	fmt.Printf("Installed in %s. Launching %s…\n", since(installStart), c.App.Name)
	args := []string{"devicectl", "device", "process", "launch", "--device", d.ID, "--terminate-existing"}
	if devicectlHasConsole() {
		// The app's output here, until it exits or Ctrl+C.
		args = append(args, "--console")
	}
	args = append(append(args, c.App.ID), appArgs...)
	cmd := command(c, "xcrun", args...)
	if err := run(cmd); err != nil {
		return fmt.Errorf("launching on %s: %w (unlock the device; with a free Apple account, trust the developer under Settings > General > VPN & Device Management)", d.Name, err)
	}
	return nil
}

// devicectlHasConsole reports whether devicectl can attach to the
// launched app's output (Xcode 16 and later).
func devicectlHasConsole() bool {
	out, _ := exec.Command("xcrun", "devicectl", "device", "process", "launch", "--help").CombinedOutput()
	return strings.Contains(string(out), "--console")
}

// installHint explains the usual causes of a failed install.
func installHint(out string) string {
	switch {
	case strings.Contains(out, "Developer Mode"):
		return "\nturn on Developer Mode on the device: Settings > Privacy & Security > Developer Mode, then restart it"
	case strings.Contains(out, "locked"):
		return "\nunlock the device and try again"
	case strings.Contains(out, "profile") || strings.Contains(out, "signature"):
		return "\nthe app's provisioning profile must include the device and match the signing certificate in your keychain"
	}
	return ""
}

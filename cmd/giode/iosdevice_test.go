package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const devicectlJSON = `{"result":{"devices":[
 {"identifier":"AAAA-1111","deviceProperties":{"name":"Jane's iPhone","osVersionNumber":"18.1"},
  "hardwareProperties":{"udid":"00008110-001A","platform":"iOS","marketingName":"iPhone 15","reality":"physical"},
  "connectionProperties":{"pairingState":"paired","tunnelState":"connected"}},
 {"identifier":"BBBB-2222","deviceProperties":{"name":"Old iPad","osVersionNumber":"17.5"},
  "hardwareProperties":{"udid":"00008020-002B","platform":"iOS","productType":"iPad13,1","reality":"physical"},
  "connectionProperties":{"pairingState":"paired","tunnelState":"unavailable"}},
 {"identifier":"CCCC-3333","deviceProperties":{"name":"Watch"},
  "hardwareProperties":{"udid":"x","platform":"watchOS","reality":"physical"},
  "connectionProperties":{"pairingState":"paired","tunnelState":"connected"}}
]}}`

func TestIOSDevices(t *testing.T) {
	devs, err := parseIOSDevices([]byte(devicectlJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 2 || !devs[0].Connected || devs[1].Connected || devs[0].Model != "iPhone 15" || devs[1].Model != "iPad13,1" {
		t.Fatalf("devices: %+v", devs)
	}
	if d, err := pickIOSDevice(devs, ""); err != nil || d.ID != "AAAA-1111" {
		t.Errorf("the only connected one: %v %v", d, err)
	}
	if d, err := pickIOSDevice(devs, "00008110-001a"); err != nil || d.Name != "Jane's iPhone" {
		t.Errorf("by UDID: %v %v", d, err)
	}
	if _, err := pickIOSDevice(devs, "Old iPad"); err == nil || !strings.Contains(err.Error(), "isn't connected") {
		t.Errorf("a disconnected one: %v", err)
	}
	if _, err := pickIOSDevice(nil, ""); err == nil || !strings.Contains(err.Error(), "Developer Mode") {
		t.Errorf("none: %v", err)
	}
	two := []iosDevice{{Name: "a", Connected: true}, {Name: "b", Connected: true}}
	if _, err := pickIOSDevice(two, ""); err == nil || !strings.Contains(err.Error(), "-device") {
		t.Errorf("two: %v", err)
	}
}

const profilePlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Name</key><string>Notes Development</string>
	<key>TeamIdentifier</key><array><string>ABCDE12345</string></array>
	<key>ProvisionedDevices</key><array><string>00008110-001A</string></array>
	<key>ExpirationDate</key><date>2099-01-01T00:00:00Z</date>
	<key>Entitlements</key>
	<dict>
		<key>application-identifier</key><string>ABCDE12345.com.example.notes</string>
		<key>get-task-allow</key><true/>
		<key>keychain-access-groups</key><array><string>ABCDE12345.*</string></array>
	</dict>
	<key>Version</key><integer>1</integer>
</dict>
</plist>`

func TestProfileChecks(t *testing.T) {
	p, err := parseProfilePlist([]byte(profilePlist))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Notes Development" || p.TeamIDs[0] != "ABCDE12345" || p.AppID != "ABCDE12345.com.example.notes" || !p.Development || p.Expires.Year() != 2099 {
		t.Fatalf("profile: %+v", p)
	}
	phone := iosDevice{Name: "Jane's iPhone", UDID: "00008110-001A"}
	if err := checkProfileForDevice(p, phone, "com.example.notes"); err != nil {
		t.Errorf("a device in the profile: %v", err)
	}
	other := iosDevice{Name: "Other", UDID: "1234"}
	if err := checkProfileForDevice(p, other, "com.example.notes"); err == nil || !strings.Contains(err.Error(), "1234") {
		t.Errorf("a device not in it: %v", err)
	}
	if err := checkProfileForDevice(p, phone, "com.example.other"); err == nil {
		t.Error("a profile for another app passed")
	}
	store := p
	store.Devices = nil
	if err := checkProfileForDevice(store, phone, "com.example.notes"); err == nil || !strings.Contains(err.Error(), "App Store profile") {
		t.Errorf("an App Store profile: %v", err)
	}
	old := p
	old.Expires = time.Now().Add(-time.Hour)
	if err := checkProfileForDevice(old, phone, "com.example.notes"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("an expired profile: %v", err)
	}
}

func TestUnzipApp(t *testing.T) {
	dir := t.TempDir()
	ipa := filepath.Join(dir, "Notes.ipa")
	f, _ := os.Create(ipa)
	z := zip.NewWriter(f)
	for name, body := range map[string]string{"Payload/Notes.app/Notes": "bin", "Payload/Notes.app/Info.plist": "plist", "../evil": "x"} {
		w, _ := z.Create(name)
		w.Write([]byte(body))
	}
	z.Close()
	f.Close()
	app, err := unzipApp(ipa, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(app) != "Notes.app" {
		t.Errorf("app at %s", app)
	}
	if b, _ := os.ReadFile(filepath.Join(app, "Notes")); string(b) != "bin" {
		t.Errorf("executable: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil")); err == nil {
		t.Error("extracted a path outside the folder")
	}
}

func TestUnzipAppLinks(t *testing.T) {
	outside := t.TempDir()
	for _, link := range []string{"../../../" + filepath.Base(outside), outside} {
		dir := t.TempDir()
		ipa := filepath.Join(dir, "Notes.ipa")
		f, err := os.Create(ipa)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		h := &zip.FileHeader{Name: "Payload/Notes.app/x"}
		h.SetMode(os.ModeSymlink | 0o777)
		w, _ := z.CreateHeader(h)
		w.Write([]byte(link))
		w, _ = z.Create("Payload/Notes.app/x/evil")
		w.Write([]byte("pwned"))
		z.Close()
		f.Close()
		// out sits beside outside, so the relative link reaches it.
		out := filepath.Join(filepath.Dir(outside), "x"+filepath.Base(outside))
		if _, err := unzipApp(ipa, out); err == nil {
			t.Errorf("a link to %q was extracted", link)
		}
		os.RemoveAll(out)
		if _, err := os.Stat(filepath.Join(outside, "evil")); err == nil {
			t.Fatalf("a file was written through a link to %q", link)
		}
	}
}

package toolinstall

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// SDKRepository lists the Android SDK's packages; sdkmanager reads it
// too.
const SDKRepository = "https://dl.google.com/android/repository/repository2-3.xml"

// Archive is a file to download.
type Archive struct {
	URL string
	// Sum is the checksum Download takes: "sha1:<hex>".
	Sum string
	// Version is the package's version, for messages.
	Version string
}

type sdkRepository struct {
	Packages []struct {
		Path     string `xml:"path,attr"`
		Obsolete string `xml:"obsolete,attr"`
		Channel  struct {
			Ref string `xml:"ref,attr"`
		} `xml:"channelRef"`
		Revision struct {
			Major string `xml:"major"`
			Minor string `xml:"minor"`
		} `xml:"revision"`
		Archives []struct {
			URL      string `xml:"complete>url"`
			Checksum struct {
				Type  string `xml:"type,attr"`
				Value string `xml:",chardata"`
			} `xml:"complete>checksum"`
			HostOS   string `xml:"host-os"`
			HostArch string `xml:"host-arch"`
		} `xml:"archives>archive"`
	} `xml:"remotePackage"`
}

// CmdlineTools finds the stable "cmdline-tools;latest" archive for goos
// and goarch in the SDK repository.
func CmdlineTools(goos, goarch string) (Archive, error) {
	resp, err := http.Get(SDKRepository)
	if err != nil {
		return Archive{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Archive{}, fmt.Errorf("%s: %s", SDKRepository, resp.Status)
	}
	return cmdlineTools(resp.Body, goos, goarch)
}

func cmdlineTools(r io.Reader, goos, goarch string) (Archive, error) {
	var repo sdkRepository
	if err := xml.NewDecoder(r).Decode(&repo); err != nil {
		return Archive{}, fmt.Errorf("read the Android SDK repository: %w", err)
	}
	host := map[string]string{"linux": "linux", "darwin": "macosx", "windows": "windows"}[goos]
	arch := map[string]string{"amd64": "x64", "arm64": "aarch64", "386": "x86"}[goarch]
	if host == "" {
		return Archive{}, fmt.Errorf("the Android SDK has no command-line tools for %s", goos)
	}
	for _, p := range repo.Packages {
		if p.Path != "cmdline-tools;latest" || p.Obsolete == "true" || p.Channel.Ref != "channel-0" {
			continue
		}
		for _, a := range p.Archives {
			if a.HostOS != host || a.HostArch != "" && a.HostArch != arch || a.Checksum.Type != "sha1" {
				continue
			}
			url := a.URL
			if !strings.Contains(url, "://") {
				url = SDKRepository[:strings.LastIndex(SDKRepository, "/")+1] + url
			}
			v := p.Revision.Major
			if p.Revision.Minor != "" {
				v += "." + p.Revision.Minor
			}
			return Archive{URL: url, Sum: "sha1:" + strings.TrimSpace(a.Checksum.Value), Version: v}, nil
		}
	}
	return Archive{}, fmt.Errorf("the Android SDK repository lists no command-line tools for %s/%s", goos, goarch)
}

package toolinstall

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
)

// adoptium is Eclipse Adoptium's API, which lists Temurin JDK builds.
const adoptium = "https://api.adoptium.net/v3/assets/latest/%d/hotspot?%s"

// JDK finds the latest Temurin JDK of a major version for goos and
// goarch.
func JDK(major int, goos, goarch string) (Archive, error) {
	osName := map[string]string{"linux": "linux", "darwin": "mac", "windows": "windows"}[goos]
	if goos == "linux" {
		if _, err := os.Stat("/etc/alpine-release"); err == nil {
			osName = "alpine-linux"
		}
	}
	arch := map[string]string{"amd64": "x64", "arm64": "aarch64"}[goarch]
	if osName == "" || arch == "" {
		return Archive{}, fmt.Errorf("no Temurin JDK is built for %s/%s", goos, goarch)
	}
	q := url.Values{"os": {osName}, "architecture": {arch}, "image_type": {"jdk"}, "vendor": {"eclipse"}}
	u := fmt.Sprintf(adoptium, major, q.Encode())
	resp, err := http.Get(u)
	if err != nil {
		return Archive{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Archive{}, fmt.Errorf("%s: %s", u, resp.Status)
	}
	return jdkAsset(resp.Body)
}

func jdkAsset(r io.Reader) (Archive, error) {
	var assets []struct {
		Binary struct {
			Package struct {
				Link     string `json:"link"`
				Checksum string `json:"checksum"`
				Name     string `json:"name"`
			} `json:"package"`
		} `json:"binary"`
		ReleaseName string `json:"release_name"`
	}
	if err := json.NewDecoder(r).Decode(&assets); err != nil {
		return Archive{}, fmt.Errorf("read Adoptium's JDK list: %w", err)
	}
	for _, a := range assets {
		p := a.Binary.Package
		if p.Link != "" && p.Checksum != "" {
			return Archive{URL: p.Link, Sum: "sha256:" + p.Checksum, Version: a.ReleaseName}, nil
		}
	}
	return Archive{}, fmt.Errorf("adoptium lists no JDK for this computer")
}

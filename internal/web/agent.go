package web

import (
	"regexp"
	"strings"
)

// deviceInfo is what a browser's User-Agent says about its device. It is the
// device's own claim, so it is for display only.
type deviceInfo struct{ Type, OS, Browser, Model string }

var (
	androidVersion = regexp.MustCompile(`Android ([0-9.]+)(?:; ([^;)]+))?`)
	iosVersion     = regexp.MustCompile(`OS ([0-9]+(?:_[0-9]+)?)`)
)

func parseAgent(ua string) deviceInfo {
	var d deviceInfo
	has := func(s string) bool { return strings.Contains(ua, s) }
	ios := func(name string) string {
		if m := iosVersion.FindStringSubmatch(ua); m != nil {
			return name + " " + strings.ReplaceAll(m[1], "_", ".")
		}
		return name
	}
	switch {
	case has("iPhone"):
		d.Type, d.OS, d.Model = "Phone", ios("iOS"), "iPhone"
	case has("iPad"):
		d.Type, d.OS, d.Model = "Tablet", ios("iPadOS"), "iPad"
	case has("Android"):
		d.Type, d.OS = "Tablet", "Android"
		if has("Mobile") {
			d.Type = "Phone"
		}
		if m := androidVersion.FindStringSubmatch(ua); m != nil {
			d.OS = "Android " + m[1]
			// Current Chrome sends "K" instead of the model.
			if model, _, _ := strings.Cut(m[2], " Build/"); model != "K" && model != "wv" {
				d.Model = model
			}
		}
	case has("Windows NT 10.0"):
		d.Type, d.OS = "Computer", "Windows 10 or 11"
	case has("Windows"):
		d.Type, d.OS = "Computer", "Windows"
	case has("CrOS"):
		d.Type, d.OS = "Computer", "ChromeOS"
	case has("Macintosh"):
		// Browsers no longer report the real macOS version.
		d.Type, d.OS = "Computer", "macOS"
	case has("Linux"):
		d.Type, d.OS = "Computer", "Linux"
	}
	for _, b := range [][2]string{{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser", "Samsung Internet"},
		{"Firefox", "Firefox"}, {"FxiOS", "Firefox"}, {"CriOS", "Chrome"}, {"Chrome", "Chrome"}, {"Safari", "Safari"}} {
		if has(b[0]) {
			d.Browser = b[1]
			break
		}
	}
	return d
}

package main

import (
	"strings"
	"unicode/utf8"
)

// This file is part of the shared maintenance-helper source list (see the
// release workflow and installer tests); it may only use the standard library.

// truncateUTF8 shortens s to at most max bytes without cutting a multi-byte
// character in half, so Chinese or other non-ASCII text stays valid.
func truncateUTF8(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// semver is a strict MAJOR.MINOR.PATCH release number.
type semver [3]int

// parseVersion accepts only three dot-separated groups of decimal digits
// (an optional leading "v" is ignored). Anything else is reported as invalid.
func parseVersion(v string) (semver, bool) {
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var out semver
	for i, part := range parts {
		if part == "" || len(part) > 9 {
			return semver{}, false
		}
		n := 0
		for _, c := range part {
			if c < '0' || c > '9' {
				return semver{}, false
			}
			n = n*10 + int(c-'0')
		}
		out[i] = n
	}
	return out, true
}

func (a semver) compare(b semver) int {
	for i := range a {
		switch {
		case a[i] > b[i]:
			return 1
		case a[i] < b[i]:
			return -1
		}
	}
	return 0
}

// versionAtLeast reports whether v is a valid release number >= major.minor.patch.
func versionAtLeast(v string, major, minor, patch int) bool {
	parsed, ok := parseVersion(v)
	return ok && parsed.compare(semver{major, minor, patch}) >= 0
}

// versionNewer reports whether candidate is strictly newer than current.
// Unparsable values count as 0.0.0, which keeps development builds updatable
// and never treats a malformed remote tag as an upgrade.
func versionNewer(candidate, current string) bool {
	a, _ := parseVersion(candidate)
	b, _ := parseVersion(current)
	return a.compare(b) > 0
}

// wanOrTunnelInterface reports mobile-data, VPN and tunnel interfaces. The web
// console never listens on them, and UDP rules never target them.
func wanOrTunnelInterface(name string) bool {
	name = strings.ToLower(name)
	for _, prefix := range []string{"rmnet", "ccmni", "pdp", "wwan", "tun", "tap", "ppp", "ipsec", "vti"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

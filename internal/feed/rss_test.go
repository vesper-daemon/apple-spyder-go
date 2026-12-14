package feed

import (
	"strings"
	"testing"
	"time"
)

const sampleAppleRSS = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:atom="http://www.w3.org/2005/Atom">
<channel>
<title>Releases - Apple Developer</title>
<lastBuildDate>Thu, 10 Dec 2026 10:00:00 PST</lastBuildDate>
<item>
<title>macOS 27.3 RC (26C60)</title>
<link>https://developer.apple.com/news/releases/release-20261207e/</link>
<guid>https://developer.apple.com/news/releases/release-20261207e/</guid>
<description>View downloadsView release notes</description>
<pubDate>Mon, 07 Dec 2026 10:00:00 PST</pubDate>
<content:encoded><![CDATA[<ul class=links-stacked><li><a href=/download/os/ class=more>View downloads</a></li><li><a href=/go/?id=macos-27_3-rn class=more>View release notes</a></li></ul>]]></content:encoded>
</item>
<item>
<title>macOS 27.2 (26B55)</title>
<link>https://developer.apple.com/news/releases/release-20261110a/</link>
<guid>https://developer.apple.com/news/releases/release-20261110a/</guid>
<description>View downloads</description>
<pubDate>Tue, 10 Nov 2026 10:00:00 PDT</pubDate>
<content:encoded><![CDATA[<ul class=links-stacked><li><a href=/download/os/ class=more>View downloads</a></li></ul>]]></content:encoded>
</item>
<item>
<title>iOS 27.3 RC (24C65)</title>
<link>https://developer.apple.com/news/releases/release-20261207g/</link>
<guid>https://developer.apple.com/news/releases/release-20261207g/</guid>
<pubDate>Mon, 07 Dec 2026 10:00:00 PST</pubDate>
</item>
<item>
<title>iOS 27.3 RC (24C65)</title>
<link>https://developer.apple.com/news/releases/release-20261207g/</link>
<guid>https://developer.apple.com/news/releases/release-20261207g/</guid>
<pubDate>Mon, 07 Dec 2026 10:00:00 PST</pubDate>
</item>
</channel>
</rss>`

func TestParseAppleRSS(t *testing.T) {
	res, err := Parse(strings.NewReader(sampleAppleRSS))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	// Duplicate GUID within the same feed is deduplicated.
	if len(res.Releases) != 3 {
		t.Fatalf("expected 3 unique releases, got %d", len(res.Releases))
	}

	first := res.Releases[0]
	if first.Title != "macOS 27.3 RC (26C60)" {
		t.Errorf("unexpected title: %q", first.Title)
	}
	if first.Version != "27.3" {
		t.Errorf("expected version 27.3, got %q", first.Version)
	}
	if first.Stage != "rc" {
		t.Errorf("expected stage rc, got %q", first.Stage)
	}
	if first.Build != "26C60" {
		t.Errorf("expected build 26C60, got %q", first.Build)
	}
	if first.Fingerprint != "macos|27.3|rc||26c60" {
		t.Errorf("unexpected fingerprint: %q", first.Fingerprint)
	}
	if !first.IsBeta {
		t.Errorf("expected RC item to be classified as beta")
	}
	if first.ReleaseNotesURL != "https://developer.apple.com/go/?id=macos-27_3-rn" {
		t.Errorf("unexpected release notes URL: %q", first.ReleaseNotesURL)
	}
	if first.DownloadsURL != "https://developer.apple.com/download/os/" {
		t.Errorf("unexpected downloads URL: %q", first.DownloadsURL)
	}

	wantTime := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	if !first.PublishedAt.Equal(wantTime) {
		t.Errorf("expected published time %v, got %v", wantTime, first.PublishedAt)
	}

	second := res.Releases[1]
	if second.IsBeta {
		t.Errorf("expected stable macOS release not to be beta")
	}
	wantPDT := time.Date(2026, 11, 10, 17, 0, 0, 0, time.UTC)
	if !second.PublishedAt.Equal(wantPDT) {
		t.Errorf("expected PDT published time %v, got %v", wantPDT, second.PublishedAt)
	}
}

func TestParseReleaseTitleEdgeCases(t *testing.T) {
	cases := []struct {
		title       string
		wantOK      bool
		product     string
		version     string
		stage       string
		rev         string
		build       string
		fingerprint string
	}{
		{
			title:       "26.3 iOS RC (24C65)",
			wantOK:      true,
			product:     "iOS",
			version:     "26.3",
			stage:       "rc",
			build:       "24C65",
			fingerprint: "ios|26.3|rc||24c65",
		},
		{
			title:       "iPadOS 27.3 beta 2 v2 (24C5049f)",
			wantOK:      true,
			product:     "iPadOS",
			version:     "27.3",
			stage:       "beta 2",
			rev:         "v2",
			build:       "24C5049f",
			fingerprint: "ipados|27.3|beta 2|v2|24c5049f",
		},
		{
			title:       "HomeView Software 27.3 (24V669)",
			wantOK:      true,
			product:     "HomeView Software",
			version:     "27.3",
			build:       "24V669",
			fingerprint: "homeview software|27.3|||24v669",
		},
		{
			title:       "AirPods Firmware 7B21 (7B21)",
			wantOK:      true,
			product:     "AirPods",
			version:     "",
			build:       "7B21",
			fingerprint: "airpods||||7b21",
		},
		{
			title:       "visionOS 27.3 (24N310)",
			wantOK:      true,
			product:     "visionOS",
			version:     "27.3",
			build:       "24N310",
			fingerprint: "visionos|27.3|||24n310",
		},
		{
			title:  "App Store Connect Update",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		got, ok := ParseReleaseTitle(tc.title)
		if ok != tc.wantOK {
			t.Errorf("ParseReleaseTitle(%q) ok=%v, want %v", tc.title, ok, tc.wantOK)
			continue
		}
		if !tc.wantOK {
			continue
		}
		if got.Product != tc.product || got.Version != tc.version || got.Stage != tc.stage || got.Rev != tc.rev || got.Build != tc.build || got.Fingerprint != tc.fingerprint {
			t.Errorf("ParseReleaseTitle(%q) = %+v, want product=%q version=%q stage=%q rev=%q build=%q fp=%q",
				tc.title, got, tc.product, tc.version, tc.stage, tc.rev, tc.build, tc.fingerprint)
		}
	}

	// Same version with different hardware-specific builds must produce distinct fingerprints.
	a, _ := ParseReleaseTitle("macOS 27.2.1 (26B131)")
	b, _ := ParseReleaseTitle("macOS 27.2.1 (26B135)")
	if a.Fingerprint == b.Fingerprint {
		t.Fatalf("expected distinct fingerprints for different builds, both were %q", a.Fingerprint)
	}
}

func TestMatchProduct(t *testing.T) {
	products := []string{"macOS"}

	if p, ok := MatchProduct("macOS 27.3 RC (26C60)", products); !ok || p != "macOS" {
		t.Fatalf("expected macOS match, got %q (%v)", p, ok)
	}
	if _, ok := MatchProduct("iOS 27.3 RC (24C65)", products); ok {
		t.Fatalf("did not expect iOS to match macOS filter")
	}
	// Ensure "iOS" never matches "visionOS"
	if _, ok := MatchProduct("visionOS 27.3 (24N310)", []string{"iOS"}); ok {
		t.Fatalf("iOS must not match visionOS")
	}
}

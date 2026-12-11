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
</channel>
</rss>`

func TestParseAppleRSS(t *testing.T) {
	res, err := Parse(strings.NewReader(sampleAppleRSS))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if len(res.Releases) != 3 {
		t.Fatalf("expected 3 releases, got %d", len(res.Releases))
	}

	first := res.Releases[0]
	if first.Title != "macOS 27.3 RC (26C60)" {
		t.Errorf("unexpected title: %q", first.Title)
	}
	if first.Version != "27.3" {
		t.Errorf("expected version 27.3, got %q", first.Version)
	}
	if first.Build != "26C60" {
		t.Errorf("expected build 26C60, got %q", first.Build)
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

	// Verify PST (-0800) converted accurately to UTC (10:00 PST = 18:00 UTC)
	wantTime := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	if !first.PublishedAt.Equal(wantTime) {
		t.Errorf("expected published time %v, got %v", wantTime, first.PublishedAt)
	}

	second := res.Releases[1]
	if second.IsBeta {
		t.Errorf("expected stable macOS release not to be beta")
	}
	// Verify PDT (-0700) converted accurately to UTC (10:00 PDT = 17:00 UTC)
	wantPDT := time.Date(2026, 11, 10, 17, 0, 0, 0, time.UTC)
	if !second.PublishedAt.Equal(wantPDT) {
		t.Errorf("expected PDT published time %v, got %v", wantPDT, second.PublishedAt)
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
}

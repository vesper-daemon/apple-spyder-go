package feed

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const appleDeveloperBaseURL = "https://developer.apple.com"

var (
	betaPattern        = regexp.MustCompile(`\b(?i:RC|Release Candidate|beta)\b`)
	buildNumberPattern = regexp.MustCompile(`\(([0-9A-Za-z]+)\)\s*$`)
	versionPattern     = regexp.MustCompile(`\b(\d+(?:\.\d+)+)\b`)
	anchorHrefPattern  = regexp.MustCompile(`(?i)<a\s+[^>]*href=["']?([^"'\s>]+)["']?[^>]*>(.*?)</a>`)
	tzOffsets           = map[string]string{
		"PST": "-0800",
		"PDT": "-0700",
		"MST": "-0700",
		"MDT": "-0600",
		"CST": "-0600",
		"CDT": "-0500",
		"EST": "-0500",
		"EDT": "-0400",
		"GMT": "+0000",
		"UTC": "+0000",
	}
)

// Release represents a parsed Apple Developer release entry.
type Release struct {
	GUID            string    `json:"guid"`
	Title           string    `json:"title"`
	Product         string    `json:"product"`
	Version         string    `json:"version,omitempty"`
	Build           string    `json:"build,omitempty"`
	IsBeta          bool      `json:"is_beta"`
	Link            string    `json:"link"`
	ReleaseNotesURL string    `json:"release_notes_url,omitempty"`
	DownloadsURL    string    `json:"downloads_url,omitempty"`
	WrikeTaskURL    string    `json:"wrike_task_url,omitempty"`
	PublishedAt     time.Time `json:"published_at"`
	RawPubDate      string    `json:"raw_pub_date"`
}

// FeedResult represents the parsed Apple Developer RSS feed.
type FeedResult struct {
	Title         string
	LastBuildDate time.Time
	RawBuildDate  string
	Releases      []Release
}

type rssDocument struct {
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	LastBuildDate string    `xml:"lastBuildDate"`
	Items         []rssItem `xml:"item"`
}

type rssItem struct {
	Title          string `xml:"title"`
	Link           string `xml:"link"`
	GUID           string `xml:"guid"`
	Description    string `xml:"description"`
	PubDate        string `xml:"pubDate"`
	ContentEncoded string `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
}

// Client fetches and parses Apple Developer RSS feeds.
type Client struct {
	httpClient *http.Client
	userAgent  string
}

// NewClient creates a new RSS feed client.
func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		httpClient: httpClient,
		userAgent:  "apple-spyder-go/1.0 (+https://github.com/vesper-daemon/apple-spyder-go)",
	}
}

// Fetch downloads and parses the RSS feed from the given URL.
func (c *Client) Fetch(ctx context.Context, feedURL string) (*FeedResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create feed request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/rss+xml, application/xml, text/xml")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch feed %q: %w", feedURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("feed returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	return Parse(resp.Body)
}

// Parse parses an Apple Developer RSS XML stream into a FeedResult.
func Parse(r io.Reader) (*FeedResult, error) {
	var doc rssDocument
	dec := xml.NewDecoder(r)
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode rss xml: %w", err)
	}

	res := &FeedResult{
		Title:        strings.TrimSpace(doc.Channel.Title),
		RawBuildDate: strings.TrimSpace(doc.Channel.LastBuildDate),
		Releases:     make([]Release, 0, len(doc.Channel.Items)),
	}
	if res.RawBuildDate != "" {
		if t, err := ParsePubDate(res.RawBuildDate); err == nil {
			res.LastBuildDate = t
		}
	}

	for _, item := range doc.Channel.Items {
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.Link)
		guid := strings.TrimSpace(item.GUID)
		if guid == "" {
			guid = link
		}
		if guid == "" {
			guid = title + "|" + strings.TrimSpace(item.PubDate)
		}

		pubDate, _ := ParsePubDate(item.PubDate)
		rnURL, dlURL := extractLinks(item.ContentEncoded)

		rel := Release{
			GUID:            guid,
			Title:           title,
			Version:         ExtractVersion(title),
			Build:           extractBuild(title),
			IsBeta:          IsBetaTitle(title),
			Link:            link,
			ReleaseNotesURL: rnURL,
			DownloadsURL:    dlURL,
			PublishedAt:     pubDate,
			RawPubDate:      strings.TrimSpace(item.PubDate),
		}
		res.Releases = append(res.Releases, rel)
	}

	return res, nil
}

// MatchProduct returns the first product keyword matched in title (word-boundary match),
// or ("", false) if none match.
func MatchProduct(title string, products []string) (string, bool) {
	for _, p := range products {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		pattern := regexp.MustCompile(`\b(?i:` + regexp.QuoteMeta(trimmed) + `)\b`)
		if pattern.MatchString(title) {
			return trimmed, true
		}
	}
	return "", false
}

// IsBetaTitle reports whether a release title represents a Beta or Release Candidate build.
func IsBetaTitle(title string) bool {
	return betaPattern.MatchString(title)
}

func extractBuild(title string) string {
	matches := buildNumberPattern.FindStringSubmatch(strings.TrimSpace(title))
	if len(matches) == 2 {
		return matches[1]
	}
	return ""
}

// ExtractVersion extracts a dotted version number (e.g. "27.2.1" or "15.4") from a release title.
func ExtractVersion(title string) string {
	matches := versionPattern.FindStringSubmatch(strings.TrimSpace(title))
	if len(matches) == 2 {
		return matches[1]
	}
	return ""
}

func extractLinks(htmlContent string) (releaseNotesURL, downloadsURL string) {
	if htmlContent == "" {
		return "", ""
	}
	matches := anchorHrefPattern.FindAllStringSubmatch(htmlContent, -1)
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		href := strings.TrimSpace(m[1])
		label := strings.ToLower(strings.TrimSpace(m[2]))
		if strings.HasPrefix(href, "/") {
			href = appleDeveloperBaseURL + href
		}
		switch {
		case strings.Contains(label, "release notes") && releaseNotesURL == "":
			releaseNotesURL = href
		case strings.Contains(label, "download") && downloadsURL == "":
			downloadsURL = href
		}
	}
	return releaseNotesURL, downloadsURL
}

// ParsePubDate parses Apple RSS date formats, accurately handling US timezone abbreviations
// such as PST/PDT even when running on UTC servers.
func ParsePubDate(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty date")
	}

	// Replace trailing timezone abbreviations like PST/PDT with explicit numeric offsets
	// so Go's time.Parse computes the exact UTC offset on any host timezone.
	fields := strings.Fields(s)
	if len(fields) >= 2 {
		last := fields[len(fields)-1]
		if offset, ok := tzOffsets[strings.ToUpper(last)]; ok {
			fields[len(fields)-1] = offset
			normalized := strings.Join(fields, " ")
			for _, layout := range []string{time.RFC1123Z, time.RFC822Z, "Mon, 2 Jan 2006 15:04:05 -0700"} {
				if t, err := time.Parse(layout, normalized); err == nil {
					return t.UTC(), nil
				}
			}
		}
	}

	layouts := []string{
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		time.RFC3339,
		"Mon, 2 Jan 2006 15:04:05 -0700",
		"Mon, 2 Jan 2006 15:04:05 MST",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported date format %q", raw)
}

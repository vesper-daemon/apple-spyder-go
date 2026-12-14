package feed

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

const appleDeveloperBaseURL = "https://developer.apple.com"

// ProductAliases maps lowercase title keywords to canonical Apple product names,
// aligned with Hackl0us/apple-spyder.
var ProductAliases = map[string]string{
	"ios":               "iOS",
	"ipados":            "iPadOS",
	"watchos":           "watchOS",
	"tvos":              "tvOS",
	"macos":             "macOS",
	"visionos":          "visionOS",
	"xcode":             "Xcode",
	"homeview software": "HomeView Software",
	"airpods firmware":  "AirPods",
	"airpods":           "AirPods",
}

var (
	whitespaceRe      = regexp.MustCompile(`\s+`)
	buildRe           = regexp.MustCompile(`\(([^()]*)\)`)
	stageRe           = regexp.MustCompile(`(?i)\b(beta|RC|Release\s+Candidate)\b(?:\s*(\d+)\b)?`)
	revRe             = regexp.MustCompile(`(?i)\bv\.?\s*(\d+)\b`)
	versionRe         = regexp.MustCompile(`(?:^|[^0-9A-Za-z_.])(\d+(?:\.\d+)*)(?:[^0-9A-Za-z_.]|$)`)
	anchorHrefPattern = regexp.MustCompile(`(?i)<a\s+[^>]*href=["']?([^"'\s>]+)["']?[^>]*>(.*?)</a>`)

	productRe *regexp.Regexp

	tzOffsets = map[string]string{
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

func init() {
	keys := make([]string, 0, len(ProductAliases))
	for k := range ProductAliases {
		keys = append(keys, k)
	}
	// Longest keys first so "airpods firmware" matches before "airpods".
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})

	escaped := make([]string, len(keys))
	for i, k := range keys {
		escaped[i] = strings.ReplaceAll(regexp.QuoteMeta(k), `\ `, `\s+`)
	}
	// Match product tokens not glued to ASCII letters (so "iOS" never matches inside "visionOS").
	productRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z])(` + strings.Join(escaped, "|") + `)(?:[^A-Za-z]|$)`)
}

// ParsedTitle holds the structured fields extracted from an Apple release title.
type ParsedTitle struct {
	Product     string
	Version     string
	Stage       string // "", "beta", "beta 3", "rc", "rc 2"
	Rev         string // "", "v2"
	Build       string
	Fingerprint string // canonical key independent of GUID or word order
}

// IsBeta reports whether this release is a beta or Release Candidate.
func (p ParsedTitle) IsBeta() bool {
	return p.Stage != ""
}

// Release represents a parsed Apple Developer release entry.
type Release struct {
	GUID            string    `json:"guid"`
	Title           string    `json:"title"`
	Product         string    `json:"product"`
	Version         string    `json:"version,omitempty"`
	Stage           string    `json:"stage,omitempty"`
	Rev             string    `json:"rev,omitempty"`
	Build           string    `json:"build,omitempty"`
	Fingerprint     string    `json:"fingerprint,omitempty"`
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
		userAgent:  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36",
	}
}

// Fetch downloads and parses the RSS feed from the given URL.
func (c *Client) Fetch(ctx context.Context, feedURL string) (*FeedResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create feed request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Cache-Control", "no-cache")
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
// Duplicate GUIDs within a single feed payload are ignored.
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

	seenGUID := make(map[string]struct{}, len(doc.Channel.Items))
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
		if _, dup := seenGUID[guid]; dup {
			continue
		}
		seenGUID[guid] = struct{}{}

		pubDate, _ := ParsePubDate(item.PubDate)
		rnURL, dlURL := extractLinks(item.ContentEncoded)
		parsed, ok := ParseReleaseTitle(title)

		rel := Release{
			GUID:            guid,
			Title:           title,
			Link:            link,
			ReleaseNotesURL: rnURL,
			DownloadsURL:    dlURL,
			PublishedAt:     pubDate,
			RawPubDate:      strings.TrimSpace(item.PubDate),
		}
		if ok {
			rel.Product = parsed.Product
			rel.Version = parsed.Version
			rel.Stage = parsed.Stage
			rel.Rev = parsed.Rev
			rel.Build = parsed.Build
			rel.Fingerprint = parsed.Fingerprint
			rel.IsBeta = parsed.IsBeta()
		} else {
			rel.Version = ExtractVersion(title)
			rel.Build = extractBuild(title)
			rel.IsBeta = IsBetaTitle(title)
		}
		res.Releases = append(res.Releases, rel)
	}

	return res, nil
}

// ParseReleaseTitle parses an Apple release title field-by-field (build -> product -> stage -> rev -> version),
// handling varying word orders like "26.3 iOS RC (24C65)" or re-releases like "iPadOS 27.3 beta 2 v2 (24C5049f)".
// Returns (ParsedTitle, false) if the title does not contain a known Apple product alias.
func ParseReleaseTitle(title string) (ParsedTitle, bool) {
	core := strings.TrimSpace(whitespaceRe.ReplaceAllString(title, " "))
	if core == "" {
		return ParsedTitle{}, false
	}

	// 1. Extract build inside parentheses first so its digits are never mistaken for a version.
	var build string
	if matches := buildRe.FindAllStringSubmatch(core, -1); len(matches) > 0 {
		build = strings.TrimSpace(matches[len(matches)-1][1])
	}
	core = buildRe.ReplaceAllString(core, " ")

	// 2. Match canonical product alias and cut it out.
	pm := productRe.FindStringSubmatchIndex(core)
	if pm == nil {
		return ParsedTitle{}, false
	}
	rawProd := strings.ToLower(whitespaceRe.ReplaceAllString(core[pm[2]:pm[3]], " "))
	product := ProductAliases[rawProd]
	core = cutSpan(core, pm[2], pm[3])

	// 3. Match stage ("beta", "beta 2", "RC", "Release Candidate 2") and cut it out.
	var stage string
	if sm := stageRe.FindStringSubmatchIndex(core); sm != nil {
		kindRaw := strings.ToLower(core[sm[2]:sm[3]])
		kind := "rc"
		if kindRaw == "beta" {
			kind = "beta"
		}
		if sm[4] >= 0 && sm[5] >= 0 {
			stage = kind + " " + core[sm[4]:sm[5]]
		} else {
			stage = kind
		}
		core = cutSpan(core, sm[0], sm[1])
	}

	// 4. Match re-release revision ("v2", "v.2") and cut it out.
	var rev string
	if rm := revRe.FindStringSubmatchIndex(core); rm != nil {
		rev = "v" + core[rm[2]:rm[3]]
		core = cutSpan(core, rm[0], rm[1])
	}

	// 5. Match first version number ("27", "27.3", "27.2.1").
	var version string
	if vm := versionRe.FindStringSubmatchIndex(core); vm != nil {
		version = core[vm[2]:vm[3]]
	}

	fp := strings.ToLower(strings.Join([]string{product, version, stage, rev, build}, "|"))
	return ParsedTitle{
		Product:     product,
		Version:     version,
		Stage:       stage,
		Rev:         rev,
		Build:       build,
		Fingerprint: fp,
	}, true
}

func cutSpan(s string, start, end int) string {
	return s[:start] + " " + s[end:]
}

// MatchProduct returns the matched canonical product name if title matches any product
// configured in products (supporting both canonical names like "macOS", "AirPods" and custom keywords).
func MatchProduct(title string, products []string) (string, bool) {
	if parsed, ok := ParseReleaseTitle(title); ok {
		for _, p := range products {
			trimmed := strings.TrimSpace(p)
			if trimmed == "" {
				continue
			}
			canonical := trimmed
			if alias, exists := ProductAliases[strings.ToLower(whitespaceRe.ReplaceAllString(trimmed, " "))]; exists {
				canonical = alias
			}
			if strings.EqualFold(parsed.Product, canonical) {
				return parsed.Product, true
			}
		}
		return "", false
	}

	// Fallback for custom non-alias keywords configured by the user.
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
	return stageRe.MatchString(title)
}

func extractBuild(title string) string {
	matches := buildRe.FindAllStringSubmatch(strings.TrimSpace(title), -1)
	if len(matches) > 0 {
		return strings.TrimSpace(matches[len(matches)-1][1])
	}
	return ""
}

// ExtractVersion extracts a version number (e.g. "27.2.1", "15.4", or "27") from a release title
// after stripping parenthesized build numbers.
func ExtractVersion(title string) string {
	if parsed, ok := ParseReleaseTitle(title); ok && parsed.Version != "" {
		return parsed.Version
	}
	cleaned := buildRe.ReplaceAllString(strings.TrimSpace(title), " ")
	if vm := versionRe.FindStringSubmatch(cleaned); len(vm) == 2 {
		return vm[1]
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

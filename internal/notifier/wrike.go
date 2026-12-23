package notifier

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/config"
	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
)

// WrikeFolder is a compact representation of a Wrike folder/project from GET /folders.
type WrikeFolder struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Scope   string `json:"scope"`
	Project *struct {
		Status string `json:"status,omitempty"`
	} `json:"project,omitempty"`
}

// WrikeTask represents a task returned by Wrike API v4.
type WrikeTask struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Status         string   `json:"status"`
	CustomStatusID string   `json:"customStatusId,omitempty"`
	Importance     string   `json:"importance"`
	Permalink      string   `json:"permalink"`
	ParentIDs      []string `json:"parentIds,omitempty"`
	ResponsibleIDs []string `json:"responsibleIds,omitempty"`
}

type wrikeTaskListResponse struct {
	Kind string      `json:"kind"`
	Data []WrikeTask `json:"data"`
}

type wrikeFolderListResponse struct {
	Kind string        `json:"kind"`
	Data []WrikeFolder `json:"data"`
}

type wrikeDates struct {
	Type  string `json:"type"`
	Start string `json:"start"`
	Due   string `json:"due"`
}

// WrikeClient creates Wrike tasks via Wrike API v4.
type WrikeClient struct {
	httpClient *http.Client
	cfg        config.Wrike
	nowFunc    func() time.Time
}

// NewWrikeClient creates a Wrike API v4 client.
func NewWrikeClient(httpClient *http.Client, cfg config.Wrike) *WrikeClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	cfg.APIBase = strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/")
	if cfg.APIBase == "" {
		cfg.APIBase = config.DefaultWrikeAPIBase
	}
	cfg.Token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cfg.Token), "Bearer "))
	if cfg.TitleTemplate == "" {
		cfg.TitleTemplate = config.DefaultWrikeTitleTemplate
	}
	if cfg.Importance == "" {
		cfg.Importance = config.DefaultWrikeImportance
	}
	if cfg.Status == "" {
		cfg.Status = config.DefaultWrikeStatus
	}

	return &WrikeClient{
		httpClient: httpClient,
		cfg:        cfg,
		nowFunc:    time.Now,
	}
}

// Name identifies this notifier target.
func (w *WrikeClient) Name() string { return "wrike" }

// SendRelease creates a Wrike macOS update confirmation task and populates rel.WrikeTaskURL.
func (w *WrikeClient) SendRelease(ctx context.Context, rel *feed.Release) error {
	task, err := w.CreateReleaseTask(ctx, *rel)
	if err != nil {
		return err
	}
	if task.Permalink != "" {
		rel.WrikeTaskURL = task.Permalink
	}
	return nil
}

// CreateReleaseTask creates a Wrike task for the given Apple release and returns the created task.
func (w *WrikeClient) CreateReleaseTask(ctx context.Context, rel feed.Release) (*WrikeTask, error) {
	now := w.nowFunc()
	title := w.renderTitle(rel, now)
	desc := w.renderDescription(rel)

	form := url.Values{}
	form.Set("title", title)
	form.Set("description", desc)
	if w.cfg.Importance != "" {
		form.Set("importance", w.cfg.Importance)
	}
	if w.cfg.CustomStatus != "" {
		form.Set("customStatus", w.cfg.CustomStatus)
	} else if w.cfg.Status != "" {
		form.Set("status", w.cfg.Status)
	}

	if w.cfg.DueBusinessDays > 0 {
		start, due := BusinessDayRange(now, w.cfg.DueBusinessDays)
		datesJSON, err := json.Marshal(wrikeDates{
			Type:  "Planned",
			Start: start.Format("2006-01-02"),
			Due:   due.Format("2006-01-02"),
		})
		if err != nil {
			return nil, fmt.Errorf("marshal wrike dates: %w", err)
		}
		form.Set("dates", string(datesJSON))
	}

	if len(w.cfg.Responsibles) > 0 {
		respJSON, err := json.Marshal(w.cfg.Responsibles)
		if err != nil {
			return nil, fmt.Errorf("marshal wrike responsibles: %w", err)
		}
		form.Set("responsibles", string(respJSON))
	}

	endpoint := fmt.Sprintf("%s/folders/%s/tasks", w.cfg.APIBase, url.PathEscape(w.cfg.FolderID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("create wrike task request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+w.cfg.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := w.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send wrike create task request: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("wrike api error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed wrikeTaskListResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode wrike create task response: %w", err)
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("wrike create task response contained no task data")
	}
	return &parsed.Data[0], nil
}

// ListFolders lists accessible Wrike folders and projects to help discover folder_id.
func (w *WrikeClient) ListFolders(ctx context.Context) ([]WrikeFolder, error) {
	endpoint := fmt.Sprintf("%s/folders", w.cfg.APIBase)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create wrike folders request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+w.cfg.Token)

	resp, err := w.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch wrike folders: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("wrike folders api error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed wrikeFolderListResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode wrike folders response: %w", err)
	}
	return parsed.Data, nil
}

// InspectTask fetches a task by numeric web ID (e.g. "4611079484") or v4 task ID to inspect parentIds and responsibleIds.
func (w *WrikeClient) InspectTask(ctx context.Context, idOrPermalink string) (*WrikeTask, error) {
	id := strings.TrimSpace(idOrPermalink)
	var endpoint string
	if isAllDigits(id) {
		permalink := "https://www.wrike.com/open.htm?id=" + id
		endpoint = fmt.Sprintf("%s/tasks?permalink=%s", w.cfg.APIBase, url.QueryEscape(permalink))
	} else if strings.HasPrefix(id, "http://") || strings.HasPrefix(id, "https://") {
		endpoint = fmt.Sprintf("%s/tasks?permalink=%s", w.cfg.APIBase, url.QueryEscape(id))
	} else {
		endpoint = fmt.Sprintf("%s/tasks/%s", w.cfg.APIBase, url.PathEscape(id))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create wrike inspect task request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+w.cfg.Token)

	resp, err := w.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch wrike task: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("wrike task api error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed wrikeTaskListResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode wrike task response: %w", err)
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("wrike task %q not found", id)
	}
	return &parsed.Data[0], nil
}

func (w *WrikeClient) renderTitle(rel feed.Release, now time.Time) string {
	version := rel.Version
	if version == "" {
		version = feed.ExtractVersion(rel.Title)
	}
	if version == "" {
		version = rel.Title
	}
	replacer := strings.NewReplacer(
		"{{MonthYear}}", now.Format("January 2006"),
		"{{Date}}", now.Format("2006-01-02"),
		"{{Version}}", version,
		"{{Build}}", rel.Build,
		"{{Title}}", rel.Title,
	)
	return strings.TrimSpace(replacer.Replace(w.cfg.TitleTemplate))
}

func (w *WrikeClient) renderDescription(rel feed.Release) string {
	version := rel.Version
	if version == "" {
		version = feed.ExtractVersion(rel.Title)
	}
	if version == "" {
		version = rel.Title
	}

	var b strings.Builder
	b.WriteString("<br /><b>Scope</b><br />")
	b.WriteString("All MacBooks used by the employees listed below for company work, whether company-issued or personally owned. Include devices currently offsite, switched off or disconnected from office Wi-Fi.<br /><br />")

	b.WriteString("<b><u>Upgrade target ")
	b.WriteString(html.EscapeString(version))
	b.WriteString("</u></b><br /><br />")

	b.WriteString("<b>Action</b><br />")
	b.WriteString("<ol>")
	b.WriteString("<li>Confirm every MacBook you use for company work. List multiple devices in your own row.</li>")
	b.WriteString("<li>Record the model of each MacBook.</li>")
	b.WriteString("<li>Enter <b>Completed</b> only when all your listed MacBooks are updated and checked. If blocked, enter <b>Blocked</b>, with the reason and expected completion date.</li>")
	b.WriteString("</ol><br />")

	// Wrike's HTML sanitizer strips <thead>/<th>; use <table><tr><td><b>...</b></td></tr>...</table>.
	if len(w.cfg.Employees) > 0 {
		b.WriteString("<table>")
		b.WriteString("<tr><td><b>Employee</b></td><td><b>MacBook(s) / model(s)</b></td><td><b>Target macOS</b></td><td><b>Status</b></td></tr>")
		for _, emp := range w.cfg.Employees {
			models := emp.Models
			if len(models) == 0 {
				models = []string{""}
			}
			escapedModels := make([]string, len(models))
			targetLines := make([]string, len(models))
			for i, m := range models {
				escapedModels[i] = html.EscapeString(m)
				targetLines[i] = html.EscapeString(version)
			}
			b.WriteString("<tr><td>")
			b.WriteString(html.EscapeString(emp.Name))
			b.WriteString("</td><td>")
			b.WriteString(strings.Join(escapedModels, "<br />"))
			b.WriteString("</td><td>")
			b.WriteString(strings.Join(targetLines, "<br />"))
			b.WriteString("</td><td></td></tr>")
		}
		b.WriteString("</table><br /><br />")
	}

	b.WriteString(`<span style="color: #43A047;"><b>Please attach a screenshot showing your MacBook model and installed macOS version for verification.</b></span><br />`)
	b.WriteString(`<span style="color: #43A047;"><b>MacBooks without verified update completion by the deadline will have their access to the company&#39;s internal network suspended until verification is complete.</b></span><br /><br />`)

	b.WriteString("<b>Reference</b><br />")
	if rel.Link != "" {
		b.WriteString(fmt.Sprintf(`<a href="%s">%s</a><br />`, html.EscapeString(rel.Link), html.EscapeString(rel.Title)))
	}
	if rel.ReleaseNotesURL != "" {
		b.WriteString(fmt.Sprintf(`<a href="%s">Release Notes</a><br />`, html.EscapeString(rel.ReleaseNotesURL)))
	}
	b.WriteString(`<a href="https://support.apple.com/en-us/100100">Apple security releases</a><br />`)
	b.WriteString(`<a href="https://support.apple.com/en-gu/guide/deployment/depc4c80847a/web">Apple software update policy</a><br />`)

	return b.String()
}

// BusinessDayRange returns an inclusive start and due date spanning `businessDays` working days (Mon-Fri).
// For example, starting on Friday with businessDays=3 returns Friday through Tuesday (3 working days).
func BusinessDayRange(from time.Time, businessDays int) (start, due time.Time) {
	d := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, 1)
	}
	start = d
	if businessDays <= 1 {
		return start, start
	}

	remaining := businessDays - 1
	due = start
	for remaining > 0 {
		due = due.AddDate(0, 0, 1)
		if due.Weekday() != time.Saturday && due.Weekday() != time.Sunday {
			remaining--
		}
	}
	return start, due
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

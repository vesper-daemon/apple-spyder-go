package notifier

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/config"
	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
)

func TestBusinessDayRange(t *testing.T) {
	// Friday Nov 20, 2026 + 3 inclusive working days = Tuesday Nov 24, 2026 (Fri, Mon, Tue)
	fri := time.Date(2026, 11, 20, 14, 30, 0, 0, time.UTC)
	start, due := BusinessDayRange(fri, 3)
	if start.Format("2006-01-02") != "2026-11-20" {
		t.Fatalf("expected start 2026-11-20, got %s", start.Format("2006-01-02"))
	}
	if due.Format("2006-01-02") != "2026-11-24" {
		t.Fatalf("expected due 2026-11-24, got %s", due.Format("2006-01-02"))
	}

	// Saturday shifts start to Monday
	sat := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	start, due = BusinessDayRange(sat, 3)
	if start.Format("2006-01-02") != "2026-11-23" || due.Format("2006-01-02") != "2026-11-25" {
		t.Fatalf("unexpected weekend range: %s -> %s", start.Format("2006-01-02"), due.Format("2006-01-02"))
	}
}

func TestWrikeCreateReleaseTask(t *testing.T) {
	var gotAuth string
	var gotPath string
	var gotForm url.Values

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			bodyBytes, _ := io.ReadAll(r.Body)
			gotForm, _ = url.ParseQuery(string(bodyBytes))

			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(bytes.NewBufferString(`{
					"kind": "tasks",
					"data": [{
						"id": "IEAAAAI4KQABC",
						"title": "[Cybersecurity] Employee MacBook macOS Update Confirmation — December 2026",
						"status": "Active",
						"importance": "Normal",
						"permalink": "https://www.wrike.com/open.htm?id=999999"
					}]
				}`)),
			}, nil
		}),
	}

	client := NewWrikeClient(httpClient, config.Wrike{
		Enabled:         true,
		Token:           "Bearer wrike-secret",
		APIBase:         "https://wrike.example/api/v4",
		FolderID:        "IEFOLDER123",
		TitleTemplate:   config.DefaultWrikeTitleTemplate,
		Importance:      "Normal",
		Status:          "Active",
		DueBusinessDays: 3,
		Employees: []config.WrikeEmployee{
			{Name: "Fung", Models: []string{"MacBook Pro M4"}},
			{Name: "Anne", Models: []string{"MacBook Air M4", "MacBook Air M2"}},
		},
	})
	client.nowFunc = func() time.Time {
		return time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC) // Friday
	}

	rel := &feed.Release{
		GUID:            "guid-27-3",
		Title:           "macOS 27.3 (26C65)",
		Product:         "macOS",
		Version:         "27.3",
		Build:           "26C65",
		Link:            "https://developer.apple.com/news/releases/release-20261211/",
		ReleaseNotesURL: "https://developer.apple.com/go/?id=macos-27_3-rn",
	}

	if err := client.SendRelease(context.Background(), rel); err != nil {
		t.Fatalf("SendRelease failed: %v", err)
	}

	if gotAuth != "Bearer wrike-secret" {
		t.Errorf("unexpected auth header: %q", gotAuth)
	}
	if gotPath != "/api/v4/folders/IEFOLDER123/tasks" {
		t.Errorf("unexpected path: %q", gotPath)
	}
	if rel.WrikeTaskURL != "https://www.wrike.com/open.htm?id=999999" {
		t.Errorf("expected WrikeTaskURL to be populated, got %q", rel.WrikeTaskURL)
	}
	if gotForm.Get("title") != "[Cybersecurity] Employee MacBook macOS Update Confirmation — December 2026" {
		t.Errorf("unexpected task title: %q", gotForm.Get("title"))
	}
	if gotForm.Get("dates") != `{"type":"Planned","start":"2026-12-11","due":"2026-12-15"}` {
		t.Errorf("unexpected dates: %q", gotForm.Get("dates"))
	}
	if gotForm.Get("responsibles") != "" {
		t.Errorf("expected no responsibles when empty, got %q", gotForm.Get("responsibles"))
	}
	desc := gotForm.Get("description")
	for _, substr := range []string{
		"Upgrade target 27.3",
		"<tr><td><b>Employee</b></td><td><b>MacBook(s) / model(s)</b></td><td><b>Target macOS</b></td><td><b>Status</b></td></tr>",
		"<td>Fung</td><td>MacBook Pro M4</td><td>27.3</td>",
		"<td>Anne</td><td>MacBook Air M4<br />MacBook Air M2</td><td>27.3<br />27.3</td>",
		"Release Notes",
	} {
		if !strings.Contains(desc, substr) {
			t.Errorf("expected description to contain %q, got:\n%s", substr, desc)
		}
	}
	if strings.Contains(desc, "<thead") || strings.Contains(desc, "<th") {
		t.Errorf("Wrike description must not contain <thead> or <th> tags")
	}
}

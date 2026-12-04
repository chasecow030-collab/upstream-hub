package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bejix/upstream-hub/backend/global"
	"github.com/gin-gonic/gin"
)

func TestIsVersionNewer(t *testing.T) {
	tests := []struct {
		latest  string
		current string
		want    bool
	}{
		{latest: "0.2.1", current: "0.2.0", want: true},
		{latest: "v0.2.1", current: "0.2.0", want: true},
		{latest: "0.2.0", current: "v0.2.0", want: false},
		{latest: "0.1.9", current: "0.2.0", want: false},
	}
	for _, tt := range tests {
		if got := isVersionNewer(tt.latest, tt.current); got != tt.want {
			t.Fatalf("isVersionNewer(%q, %q) = %v, want %v", tt.latest, tt.current, got, tt.want)
		}
	}
}

func TestVersionEndpointReportsUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const releaseURL = "https://github.com/chasecow030-collab/upstream-hub/releases/tag/v999.0.0"
	withGitHubReleaseResponse(t, http.StatusOK, `{"tag_name":"v999.0.0","html_url":"`+releaseURL+`"}`)
	resp := requestVersion(t)

	if !resp.UpdateAvailable {
		t.Fatalf("update_available = false, want true")
	}
	if resp.LatestVersion != "v999.0.0" {
		t.Fatalf("latest_version = %q, want v999.0.0", resp.LatestVersion)
	}
	if resp.ReleaseURL != releaseURL || resp.RepoURL != "https://github.com/chasecow030-collab/upstream-hub" {
		t.Fatalf("unexpected repository or release URL: %q, %q", resp.RepoURL, resp.ReleaseURL)
	}
}

func TestVersionEndpointReportsNoUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)

	withGitHubReleaseResponse(t, http.StatusOK, `{"tag_name":"v`+global.VERSION+`"}`)
	resp := requestVersion(t)

	if resp.UpdateAvailable {
		t.Fatalf("update_available = true, want false")
	}
	if resp.LatestVersion != "v"+global.VERSION {
		t.Fatalf("latest_version = %q, want v%s", resp.LatestVersion, global.VERSION)
	}
}

func TestVersionEndpointKeepsResponseOnGitHubError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	withGitHubReleaseResponse(t, http.StatusInternalServerError, `{"message":"error"}`)
	resp := requestVersion(t)

	if resp.UpdateAvailable {
		t.Fatalf("update_available = true, want false")
	}
	if strings.TrimSpace(resp.UpdateError) == "" {
		t.Fatalf("update_error is empty")
	}
	if resp.Version != global.VERSION {
		t.Fatalf("version = %q, want %s", resp.Version, global.VERSION)
	}
}

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func withGitHubReleaseResponse(t *testing.T, status int, body string) {
	t.Helper()
	oldClient := githubReleaseClient
	githubReleaseClient = &http.Client{Transport: releaseTransport(func(req *http.Request) (*http.Response, error) {
		if want := "https://api.github.com/repos/chasecow030-collab/upstream-hub/releases/latest"; req.URL.String() != want {
			t.Fatalf("release request URL = %q, want %q", req.URL, want)
		}
		recorder := httptest.NewRecorder()
		recorder.Header().Set("Content-Type", "application/json")
		recorder.WriteHeader(status)
		_, _ = recorder.WriteString(body)
		return recorder.Result(), nil
	})}
	t.Cleanup(func() {
		githubReleaseClient = oldClient
	})
}

func requestVersion(t *testing.T) versionResponse {
	t.Helper()
	r := gin.New()
	registerVersion(r.Group("/api"), &Deps{})

	req := httptest.NewRequest(http.MethodGet, "/api/version", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp versionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

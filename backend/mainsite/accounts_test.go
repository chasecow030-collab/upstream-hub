package mainsite

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAccountSnapshot(t *testing.T) {
	body := []byte(`{"code":0,"data":{"enabled":true,
		"group":{"1":{"available_count":1},"2":{"available_count":1}},
		"account":{
			"10":{"account_name":" B ","is_available":false,"is_rate_limited":true,"rate_limit_reset_at":"2026-12-16T11:30:00Z","error_message":"private"},
			"2":{"account_name":"A","platform":"openai","group_name":"Standard","is_available":true,"credentials":{"token":"private"},"cookie":"private"}
		}}}`)
	got, err := parseAccounts(body, true)
	if err != nil || got.Available != 1 || got.Total != 2 || len(got.Items) != got.Total {
		t.Fatalf("snapshot %+v, error %v", got, err)
	}
	raw, err := json.Marshal(got)
	want := `{"available":1,"total":2,"items":[{"id":"2","name":"A","platform":"openai","group":"Standard","state":"available"},{"id":"10","name":"B","platform":"","group":"","state":"limited","until":"2026-12-16T11:30:00Z"}]}`
	if err != nil || string(raw) != want {
		t.Fatalf("unexpected account response %s", raw)
	}
	anon, err := parseAccounts(body, false)
	if err != nil || anon.Available != 1 || anon.Total != 2 || anon.Items != nil {
		t.Fatal("anonymous response should only include counts")
	}
}

func TestAccountStates(t *testing.T) {
	for _, tc := range []struct {
		input string
		state string
		timed bool
	}{
		{`"is_available":true,"is_rate_limited":true`, "available", false},
		{`"is_available":false,"has_error":true,"is_overloaded":true`, "error", false},
		{`"is_available":false,"status":"error"`, "error", false},
		{`"is_available":false,"status":"inactive"`, "paused", false},
		{`"is_available":false,"status":"active"`, "unavailable", false},
		{`"is_available":false,"is_rate_limited":true,"rate_limit_reset_at":"private"`, "limited", false},
		{`"is_available":false,"is_overloaded":true,"overload_until":"2026-12-16T15:12:00+08:00"`, "overloaded", true},
		{`"is_available":false,"temp_unschedulable_until":"2026-12-16T11:31:00Z"`, "temporary", true},
	} {
		got, err := parseAccounts([]byte(`{"data":{"enabled":true,"account":{"5":{`+tc.input+`}}}}`), true)
		if err != nil || len(got.Items) != 1 || got.Items[0].State != tc.state || (got.Items[0].Until != nil) != tc.timed || (got.Available == 1) != (tc.state == "available") {
			t.Errorf("state %s: %+v, error %v", tc.state, got, err)
		}
	}
	empty, err := parseAccounts([]byte(`{"data":{"enabled":true,"account":{}}}`), true)
	if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.Total != 0 || empty.Available != 0 {
		t.Errorf("unexpected empty snapshot %+v, error %v", empty, err)
	}
}

func TestAccountsRejectMissingData(t *testing.T) {
	for _, body := range []string{
		`<html>`, `{}`, `{"data":{"enabled":true}}`,
		`{"data":{"enabled":false,"account":{}}}`,
		`{"code":403,"data":{"enabled":true,"account":{}}}`,
		`{"data":{"enabled":true,"account":{"0":{"is_available":true}}}}`,
		`{"data":{"enabled":true,"account":{"5":{"status":"active"}}}}`,
		`{"data":{"enabled":true,"account":{"6":{"is_available":null}}}}`,
	} {
		if _, err := parseAccounts([]byte(body), true); err == nil {
			t.Errorf("invalid snapshot treated as a valid count: %s", body)
		}
	}
}

func TestAccountsReadOnly(t *testing.T) {
	t.Setenv("MAIN_SITE_URL", "https://example.invalid/")
	t.Setenv("MAIN_SITE_ADMIN_KEY", "test-key")
	t.Setenv("MAIN_SITE_JWT", "test-session")
	previous := client
	t.Cleanup(func() { client = previous })
	calls := 0
	client = &http.Client{Transport: monitorTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.URL.String() != "https://example.invalid/api/v1/admin/ops/account-availability" || r.Body != nil {
			t.Fatal("expected one read-only account availability request")
		}
		if r.Header.Get("x-api-key") != "test-key" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected admin authentication")
		}
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("private error"))}, nil
	})}
	_, err := LoadAccounts(context.Background(), true)
	if calls != 1 || err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("unexpected authorization failure: %v, requests: %d", err, calls)
	}
}

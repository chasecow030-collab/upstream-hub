package mainsite

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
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
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("private error"))}, nil
	})}
	_, err := LoadAccounts(context.Background(), true)
	if calls != 1 || err != errAccountAuth || strings.Contains(err.Error(), "private") {
		t.Fatalf("unexpected authorization failure: %v, requests: %d", err, calls)
	}
}

func TestListStates(t *testing.T) {
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	later, earlier := now.Add(time.Minute), now.Add(-time.Minute)
	yes, no := true, false
	for _, tc := range []struct {
		row   accountRow
		want  string
		timed bool
	}{
		{accountRow{Status: "active", Schedulable: &yes, RateReset: &now, TempEnd: &earlier, OverloadEnd: &earlier}, "available", false},
		{accountRow{Status: "active", Schedulable: &no}, "unavailable", false},
		{accountRow{Status: "inactive", Schedulable: &yes}, "paused", false},
		{accountRow{Status: "error", Schedulable: &yes, RateReset: &later}, "error", false},
		{accountRow{Status: "active", Schedulable: &yes, RateReset: &later}, "limited", true},
		{accountRow{Status: "active", Schedulable: &yes, OverloadEnd: &later}, "overloaded", true},
		{accountRow{Status: "active", Schedulable: &yes, TempEnd: &later}, "temporary", true},
	} {
		got, until, err := tc.row.state(now)
		if err != nil || got != tc.want || (until != nil) != tc.timed || (until != nil && !until.Equal(later)) {
			t.Errorf("want %s, got %s, until %v, error %v", tc.want, got, until, err)
		}
	}
}

func mockAccountReads(t *testing.T, key string, respond func(*http.Request) (int, string)) {
	t.Helper()
	t.Setenv("MAIN_SITE_URL", "https://example.invalid")
	t.Setenv("MAIN_SITE_ADMIN_KEY", key)
	t.Setenv("MAIN_SITE_JWT", "unrelated")
	previous := client
	t.Cleanup(func() { client = previous })
	client = &http.Client{Transport: monitorTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Body != nil || r.URL.Host != "example.invalid" ||
			r.Header.Get("x-api-key") != key || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected request or change of credentials")
		}
		switch r.URL.Path {
		case "/api/v1/admin/accounts":
			if r.URL.Query().Get("lite") != "1" || r.URL.Query().Get("sort_by") != "id" {
				t.Fatal("expected compact sorted list")
			}
		case "/api/v1/admin/ops/account-availability":
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
		code, body := respond(r)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
}

func TestScopedAccountSnapshot(t *testing.T) {
	calls := 0
	mockAccountReads(t, "adm_sc_test", func(r *http.Request) (int, string) {
		calls++
		switch r.URL.Query().Get("page") {
		case "1":
			return 200, `{"data":{"total":2,"page":1,"items":[{"id":21,"name":" B ","platform":"openai","group_ids":[5,7],"status":"active","schedulable":true,"rate_limit_reset_at":null,"credentials":{"token":"private"},"extra":{"other":"private","codex_5h_used_percent":12,"codex_7d_used_percent":80}}]}}`
		case "2":
			return 200, `{"data":{"total":2,"page":2,"items":[{"id":10,"name":"A","error_message":"private","status":"active","schedulable":true,"overload_until":"2099-03-16T05:00:00Z"}]}}`
		default:
			t.Fatal("scoped account read should not call Ops or request extra pages")
			return 500, ""
		}
	})
	s, err := LoadAccounts(context.Background(), true)
	if err != nil || calls != 2 || s.Total != 2 || s.Available != 1 || len(s.Items) != 2 ||
		s.Items[0].State != "overloaded" || s.Items[1].Name != "B" || s.Items[1].GroupID != 5 ||
		s.Quotas[21].FiveHour == nil || s.Quotas[21].FiveHour.Percent != 12 ||
		s.Quotas[21].SevenDay == nil || s.Quotas[21].SevenDay.Percent != 80 {
		t.Fatalf("wrong list snapshot: %+v (%v)", s, err)
	}
	raw, err := json.Marshal(s)
	if err != nil || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), `"groupId":"5"`) {
		t.Fatalf("invalid display projection %s", raw)
	}
	anon, err := LoadAccounts(context.Background(), false)
	raw, marshalErr := json.Marshal(anon)
	if err != nil || marshalErr != nil || string(raw) != `{"available":1,"total":2,"items":null}` {
		t.Fatalf("expected counts only, got %s (%v)", raw, err)
	}
}

func TestAccountEndpointCompatibility(t *testing.T) {
	const emptyList = `{"data":{"total":0,"page":1,"items":[]}}`
	const opsOK = `{"data":{"enabled":true,"account":{}}}`
	for _, tc := range []struct {
		key      string
		opsCode  int
		opsBody  string
		listCode int
		wantErr  string
	}{
		{"test", 403, "private", 200, ""},
		{"test", 404, "private", 200, ""},
		{"test", 200, `{"data":{"enabled":false}}`, 200, ""},
		{"adm_sc_test", 200, opsOK, 403, ""},
		{"adm_sc_test", 403, "private", 403, "403"},
		{"test", 403, "private", 401, "401"},
		{"test", 404, "private", 404, "404"},
	} {
		t.Run(tc.key+tc.wantErr, func(t *testing.T) {
			var calls []string
			mockAccountReads(t, tc.key, func(r *http.Request) (int, string) {
				if r.URL.Path == "/api/v1/admin/accounts" {
					calls = append(calls, "list")
					return tc.listCode, emptyList
				}
				calls = append(calls, "ops")
				return tc.opsCode, tc.opsBody
			})
			s, err := LoadAccounts(context.Background(), true)
			if len(calls) != 2 || (calls[0] == "list") != strings.HasPrefix(tc.key, "adm_sc_") {
				t.Fatalf("wrong order: %v", calls)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "private") {
					t.Fatalf("unexpected error %v", err)
				}
			} else if err != nil || s.Total != 0 || s.Items == nil {
				t.Fatalf("expected an empty snapshot, got %+v (%v)", s, err)
			}
		})
	}
}

func TestListRejectsIncompleteSnapshot(t *testing.T) {
	for _, body := range []string{
		`{"data":{"total":1,"items":[{"id":1,"status":"active"}]}}`,
		`{"data":{"total":1,"items":[{"id":1,"schedulable":true}]}}`,
		`{"data":{"total":1,"items":[{"id":1,"status":"active","schedulable":true,"overload_until":"bad"}]}}`,
		`{"data":{"total":1,"items":[]}}`,
		`{"data":{"total":2,"items":[{"id":1,"status":"active","schedulable":true}]}}`,
		`{"data":{"total":0,"items":[{"id":1,"status":"active","schedulable":true}]}}`,
	} {
		t.Run("invalid", func(t *testing.T) {
			mockAccountReads(t, "adm_sc_test", func(r *http.Request) (int, string) {
				return 200, body
			})
			s, err := LoadAccounts(context.Background(), true)
			if err == nil || s.Total != 0 || s.Items != nil || s.Quotas != nil {
				t.Errorf("incomplete snapshot returned %+v", s)
			}
		})
	}
}

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newBatchTestApp(t *testing.T) (*App, string) {
	t.Helper()
	cfg := defaultConfig()
	cfg.APIKey = "test-api-key"
	cfg.Storage.SQLitePath = ""
	cfg.Admin.Enabled = true
	cfg.Admin.Password = "admin-secret"
	state, err := newServerState(cfg)
	if err != nil {
		t.Fatalf("newServerState failed: %v", err)
	}
	t.Cleanup(func() {
		_ = state.Close()
	})
	app := &App{State: state}
	return app, app.issueAdminToken()
}

func postBatch(t *testing.T, app *App, token string, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/admin/accounts/batch", bytes.NewReader([]byte(body)))
	request.Header.Set("X-Admin-Token", token)
	recorder := httptest.NewRecorder()
	app.handleAdminAccountsBatch(recorder, request)
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("response is not json: %v (%s)", err, recorder.Body.String())
	}
	return recorder.Code, payload
}

func TestBatchEmailListSplitting(t *testing.T) {
	got := splitBatchEmailList("a@x.com\nb@x.com, c@x.com;\n\n d@x.com ")
	want := []string{"a@x.com", "b@x.com", "c@x.com", "d@x.com"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("string form: got %v want %v", got, want)
	}
	got = splitBatchEmailList([]any{"a@x.com", " b@x.com "})
	if strings.Join(got, ",") != "a@x.com,b@x.com" {
		t.Fatalf("array form: got %v", got)
	}
}

func TestBatchTextSegmentSplitting(t *testing.T) {
	text := strings.Join([]string{
		`{"email":"a@x.com",`,
		` "user_id":"u1"}`,
		"---",
		"token_v2=abc; notion_user_id=u2",
		"=====",
		`{"email":"b@x.com","user_id":"u3"}`,
		`{"email":"c@x.com","user_id":"u4"}`,
	}, "\n")
	segments := splitBatchTextSegments(text)
	if len(segments) != 4 {
		t.Fatalf("expected 4 segments, got %d: %#v", len(segments), segments)
	}
	if !strings.Contains(segments[0], "a@x.com") || !strings.Contains(segments[0], "u1") {
		t.Fatalf("multi-line json segment lost lines: %q", segments[0])
	}
	if segments[1] != "token_v2=abc; notion_user_id=u2" {
		t.Fatalf("cookie segment mismatch: %q", segments[1])
	}
	if !strings.Contains(segments[2], "b@x.com") || !strings.Contains(segments[3], "c@x.com") {
		t.Fatalf("jsonl split mismatch: %#v", segments[2:])
	}
}

func TestBatchSegmentSniffing(t *testing.T) {
	probeSegment := `{"email":"a@x.com","user_id":"u1","space_id":"s1","client_version":"v1","cookies":[{"name":"token_v2","value":"abc"}]}`
	request, err := batchSegmentToImportRequest(probeSegment)
	if err != nil {
		t.Fatalf("probe_json segment rejected: %v", err)
	}
	if request.ProbeJSONText == "" {
		t.Fatal("probe_json segment should populate probe_json_text")
	}
	if request.Email != "a@x.com" {
		t.Fatalf("probe email not lifted: %q", request.Email)
	}

	request, err = batchSegmentToImportRequest("token_v2=abc; notion_user_id=u1")
	if err != nil {
		t.Fatalf("cookie segment rejected: %v", err)
	}
	if request.CookieHeader == "" || request.ProbeJSONText != "" {
		t.Fatalf("cookie segment mapped wrong: %+v", request)
	}

	if _, err := batchSegmentToImportRequest("hello=world; foo=bar"); err == nil {
		t.Fatal("cookie dump without a notion cookie should not be accepted")
	}
	if _, err := batchSegmentToImportRequest("just some prose"); err == nil {
		t.Fatal("prose should not be accepted")
	}
	if _, err := batchSegmentToImportRequest(`{"unrelated":"value"}`); err == nil {
		t.Fatal("json without account fields should not be accepted")
	}
}

func TestBatchTaskBuildingRejectsEmptyAndDuplicates(t *testing.T) {
	if _, err := buildAdminBatchTasks(map[string]any{}); err == nil {
		t.Fatal("empty payload should be rejected")
	}
	tasks, err := buildAdminBatchTasks(map[string]any{"emails": "a@x.com, A@X.com, nope"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(tasks))
	}
	if tasks[0].decodeErr != nil {
		t.Fatalf("first email should be accepted: %v", tasks[0].decodeErr)
	}
	if tasks[1].decodeErr == nil {
		t.Fatal("case-insensitive duplicate should be flagged")
	}
	if tasks[2].decodeErr == nil {
		t.Fatal("malformed email should be flagged")
	}
	for _, task := range tasks {
		if task.action != adminBatchActionLoginStarted {
			t.Fatalf("emails form should map to login_started, got %q", task.action)
		}
	}
}

func TestHandleAdminAccountsBatchRejectsBadRequests(t *testing.T) {
	app, token := newBatchTestApp(t)

	request := httptest.NewRequest(http.MethodGet, "/admin/accounts/batch", nil)
	request.Header.Set("X-Admin-Token", token)
	recorder := httptest.NewRecorder()
	app.handleAdminAccountsBatch(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET should be 405, got %d", recorder.Code)
	}

	recorder = httptest.NewRecorder()
	app.handleAdminAccountsBatch(recorder, httptest.NewRequest(http.MethodPost, "/admin/accounts/batch", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("missing token should be 401, got %d", recorder.Code)
	}

	status, payload := postBatch(t, app, token, `{}`)
	if status != http.StatusBadRequest {
		t.Fatalf("empty body should be 400, got %d", status)
	}
	if !strings.Contains(stringValue(payload["detail"]), "unsupported batch payload") {
		t.Fatalf("detail should list supported shapes, got %q", stringValue(payload["detail"]))
	}

	emails := make([]string, 0, adminAccountsBatchLimit+1)
	for i := 0; i <= adminAccountsBatchLimit; i++ {
		emails = append(emails, fmt.Sprintf("user%d@example.com", i))
	}
	status, payload = postBatch(t, app, token, fmt.Sprintf(`{"emails":%q}`, strings.Join(emails, "\n")))
	if status != http.StatusBadRequest {
		t.Fatalf("oversized batch should be 400, got %d", status)
	}
	if !strings.Contains(stringValue(payload["detail"]), "batch too large") {
		t.Fatalf("unexpected detail: %q", stringValue(payload["detail"]))
	}
}

func TestHandleAdminAccountsBatchIsolatesFailures(t *testing.T) {
	app, token := newBatchTestApp(t)
	status, payload := postBatch(t, app, token, `{"items":[{"email":""}],"text":"just some prose","active":"missing@example.com"}`)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d (%v)", status, payload)
	}
	if payload["processed"] != float64(3) || payload["failed"] != float64(3) || payload["succeeded"] != float64(0) {
		t.Fatalf("unexpected counters: %v", payload)
	}
	items, ok := payload["items"].([]any)
	if !ok || len(items) != 3 {
		t.Fatalf("expected 3 items, got %v", payload["items"])
	}
	for _, raw := range items {
		item := mapValue(raw)
		if item["ok"] != false {
			t.Fatalf("item should have failed: %v", item)
		}
		if strings.TrimSpace(stringValue(item["detail"])) == "" {
			t.Fatalf("failed item must explain why: %v", item)
		}
	}
	if mapValue(payload["accounts"]) == nil {
		t.Fatal("response should embed the accounts payload")
	}
	if action := stringValue(mapValue(items[2])["action"]); action != adminBatchActionActivated {
		t.Fatalf("active handling should report %q, got %q", adminBatchActionActivated, action)
	}
}

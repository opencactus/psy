package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"psy/pkg/api"
)

func TestTelemostGroupLifecycleAndAccess(t *testing.T) {
	ctx := t.Context()
	db := managementTestDB(t)
	app := &App{DB: db, InternalToken: "test-internal", SessionTTL: time.Hour}
	router := app.routes()
	flow, member, outsider, staff := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	digest, err := bcrypt.GenerateFromPassword([]byte("login-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO management_flows (id, number) VALUES ($1, 23)`, []any{flow}},
		{`INSERT INTO management_users (id, email, password_hash, role)
			VALUES ($1, 'eligible@example.test', $4, 'participant'),
			       ($2, 'outsider@example.test', $4, 'participant'),
			       ($3, 'staff@example.test', $4, 'owner')`, []any{member, outsider, staff, string(digest)}},
		{`INSERT INTO management_services (id, title, category_id)
			SELECT gen_random_uuid(), 'Training', id FROM management_categories WHERE requires_group LIMIT 1`, nil},
		{`INSERT INTO management_orders (id, user_id, service_id, service_title, service_price, status)
			SELECT gen_random_uuid(), $1, id, title, 100, 'SUCCESS' FROM management_services`, []any{member}},
	} {
		if _, err := db.Exec(ctx, fixture.query, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}
	session := func(id uuid.UUID) (string, string) {
		t.Helper()
		value, err := app.createSession(ctx, db, id.String())
		if err != nil {
			t.Fatal(err)
		}
		var csrf string
		if err := db.QueryRow(ctx, "SELECT csrf FROM management_sessions WHERE token_hash = $1", hashSecret(value)).Scan(&csrf); err != nil {
			t.Fatal(err)
		}
		return value, csrf
	}
	staffCookie, csrf := session(staff)
	memberCookie, _ := session(member)
	outsiderCookie, _ := session(outsider)
	call := func(method, path, cookie string, internal bool, payload any, status int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "management_session", Value: cookie})
			r.Header.Set("X-CSRF-Token", csrf)
		}
		if internal {
			r.Header.Set("Authorization", "Bearer test-internal")
		}
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, r)
		if resp.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, resp.Code, status, resp.Body)
		}
		return resp
	}
	group := struct {
		ID string `json:"id"`
	}{}
	created := call("POST", "/api/v1/owner/groups", staffCookie, false, map[string]string{
		"flow_id": flow.String(), "note": "Пример", "chat_url": "https://example.test/ignore",
	}, 201)
	if err := json.Unmarshal(created.Body.Bytes(), &group); err != nil || !api.ValidTransactionID(group.ID) {
		t.Fatalf("invalid group response: %s", created.Body)
	}
	path := api.GroupChatPath(group.ID)
	login := call("GET", path, "", false, nil, 303)
	if login.Header().Get("Location") != "/office/login?next="+url.QueryEscape(path) {
		t.Fatalf("login did not preserve the group: %s", login.Header().Get("Location"))
	}
	form := url.Values{"email": {"eligible@example.test"}, "password": {"login-password"}}
	loginReq := httptest.NewRequest("POST", login.Header().Get("Location"), strings.NewReader(form.Encode()))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	signedIn := httptest.NewRecorder()
	router.ServeHTTP(signedIn, loginReq)
	if signedIn.Code != 303 || signedIn.Header().Get("Location") != path || chatReturnPath("//example.test") != "" {
		t.Fatal("login did not return to a validated group path")
	}

	claim := "/internal/telemost/chats/claim"
	update := "/internal/telemost/chats/" + group.ID
	invites := "/internal/telemost/invites/"
	call("POST", claim, "", false, nil, 403)
	first := call("POST", claim, "", true, nil, 200)
	var job api.TelemostChatJob
	if err := json.Unmarshal(first.Body.Bytes(), &job); err != nil || job.GroupName != "1 Группа 23 Поток" || job.ChatID != "" {
		t.Fatalf("unexpected chat job: %s", first.Body)
	}
	call("POST", claim, "", true, nil, 204)
	call("POST", "/api/v1/owner/groups/"+group.ID+"/members", staffCookie, false, map[string]string{"user_id": member.String()}, 201)
	call("GET", invites+"next", "", true, nil, 204)
	call("GET", path, memberCookie, false, nil, 409)
	result := api.TelemostChatResult{AttemptID: job.AttemptID, Status: "created", ChatID: "0/0/" + uuid.NewString()}
	call("PUT", update, "", true, result, 204)
	call("PUT", update, "", true, result, 204)
	second := call("POST", claim, "", true, nil, 200)
	if err := json.Unmarshal(second.Body.Bytes(), &job); err != nil || job.ChatID != result.ChatID || job.AttemptID == result.AttemptID {
		t.Fatalf("link job did not resume from the saved ID: %s", second.Body)
	}
	call("PUT", update, "", true, result, 409)
	result.AttemptID, result.Status, result.InviteHash = job.AttemptID, "ready", uuid.NewString()
	call("PUT", update, "", true, result, 204)
	call("GET", path, outsiderCookie, false, nil, 404)
	for _, cookie := range []string{memberCookie, staffCookie} {
		joined := call("GET", path, cookie, false, nil, 303)
		if joined.Header().Get("Location") != "https://telemost.yandex.ru/join#"+result.InviteHash || joined.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("authorized redirect or privacy headers missing")
		}
	}
	groups := call("GET", "/api/v1/groups", memberCookie, false, nil, 200)
	if strings.Contains(groups.Body.String(), result.InviteHash) || !strings.Contains(groups.Body.String(), path) {
		t.Fatal("groups must expose only the platform link")
	}
	call("POST", "/api/v1/owner/groups/"+group.ID+"/members", staffCookie, false, map[string]string{"user_id": outsider.String()}, 201)
	notice := call("GET", invites+"next", "", true, nil, 200)
	var event api.GroupChatInviteEvent
	if err := json.Unmarshal(notice.Body.Bytes(), &event); err != nil || event.Validate() != nil ||
		event.AccountID != member.String() || event.GroupID != group.ID || event.CustomerEmail != "eligible@example.test" {
		t.Fatalf("unexpected invite: %s", notice.Body)
	}
	call("DELETE", invites+group.ID+"/"+event.AccountID, "", true, nil, 204)
	call("POST", "/api/v1/owner/groups/"+group.ID+"/members", staffCookie, false, map[string]string{"user_id": member.String()}, 201)
	call("GET", invites+"next", "", true, nil, 204)
	call("POST", claim, "", true, nil, 204)
}

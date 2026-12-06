package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMethodistCanCreateGroupCalendarWithoutContentOrPayments(t *testing.T) {
	db := managementTestDB(t)
	app := &App{DB: db, SessionTTL: time.Hour}
	groupID, userID, formerID := uuid.New(), uuid.New(), uuid.New()
	if _, err := db.Exec(t.Context(), `
		INSERT INTO management_users (id, email, password_hash, role) VALUES
		($1, 'former@example.com', '', 'methodist'), ($2, 'methodist@example.com', '', 'participant')
	`, formerID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO management_groups (id, name) VALUES ($1, 'QA')`, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), "INSERT INTO management_group_members (group_id, user_id) VALUES ($1, $2)", groupID, userID); err != nil {
		t.Fatal(err)
	}
	if err := app.ensureStaffAccount(t.Context(), "methodist", "methodist@example.com", "fixture-password"); err != nil {
		t.Fatal(err)
	}
	var role string
	if err := db.QueryRow(t.Context(), "SELECT role FROM management_users WHERE id = $1", userID).Scan(&role); err != nil || role != "methodist" {
		t.Fatal("configured methodist did not keep existing account")
	}

	var created atomic.Bool
	calendar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "login" || password != "test-credential" {
			http.Error(w, "missing authentication", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == "PROPFIND" && r.URL.Path == "/":
			davTestResponse(w, "/principal/", "<d:current-user-principal><d:href>/principal/</d:href></d:current-user-principal>")
		case r.Method == "PROPFIND" && r.URL.Path == "/principal/":
			davTestResponse(w, "/principal/", "<c:calendar-home-set><d:href>/home/</d:href></c:calendar-home-set>")
		case r.Method == "MKCALENDAR" && r.URL.Path == "/home/psy-"+groupID.String()+"/":
			created.Store(true)
			w.WriteHeader(http.StatusCreated)
		case r.Method == "PROPFIND" && r.URL.Path == "/home/":
			if r.Header.Get("Depth") != "1" {
				t.Error("calendar discovery did not enumerate collections")
			}
			if !created.Load() {
				davTestResponse(w, "/home/", "<d:resourcetype><d:collection/></d:resourcetype>")
				return
			}
			davTestResponse(w, "/home/events-123/", "<d:displayname>psy-"+groupID.String()+"</d:displayname><d:resourcetype><d:collection/><c:calendar/></d:resourcetype>")
		case r.Method == "PROPPATCH" && r.URL.Path == "/home/events-123/":
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "Рабочий &amp; учебный") {
				t.Error("calendar update did not XML-escape the requested name")
			}
			davTestResponse(w, r.URL.Path, "<d:displayname/>")
		default:
			http.NotFound(w, r)
		}
	}))
	defer calendar.Close()

	app.Calendar = calendarDAV{origin: calendar.URL, login: "login", password: "test-credential"}
	session := httptest.NewRecorder()
	if err := app.startSession(session, httptest.NewRequest(http.MethodGet, "/office/", nil), userID.String()); err != nil {
		t.Fatal(err)
	}
	var csrf string
	if err := db.QueryRow(t.Context(), "SELECT csrf FROM management_sessions WHERE user_id = $1", userID).Scan(&csrf); err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.AddCookie(session.Result().Cookies()[0])
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Content-Type", "application/json")
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, req)
		return reply
	}
	for _, path := range []string{
		"/api/v1/purchases", "/api/v1/owner/participants/" + userID.String() + "/purchases",
		"/api/v1/owner/services", "/api/v1/owner/reviews", "/api/v1/owner/homepage", "/api/v1/owner/courses",
	} {
		if got := request(http.MethodGet, path, "").Code; got != http.StatusForbidden {
			t.Errorf("%s returned %d for methodist", path, got)
		}
	}
	office := request(http.MethodGet, "/office/?tab=content", "").Body.String()
	if strings.Contains(office, "tab=content") || !strings.Contains(office, "calendar.yandex.ru") {
		t.Fatal("methodist cabinet navigation does not match allowed features")
	}
	calendarPath := "/api/v1/owner/groups/" + groupID.String() + "/calendar"
	if res := request(http.MethodPost, calendarPath, `{"name":"Рабочий & учебный"}`); res.Code != http.StatusOK {
		t.Fatalf("create calendar returned %d: %s", res.Code, res.Body)
	}
	if res := request(http.MethodPatch, calendarPath, `{"name":"Другое название"}`); res.Code != http.StatusForbidden {
		t.Fatalf("methodist renamed a calendar via PATCH: %d", res.Code)
	}
	if res := request(http.MethodPost, calendarPath, `{"name":"Другое название"}`); res.Code != http.StatusConflict {
		t.Fatalf("methodist renamed an existing calendar via POST: %d", res.Code)
	}
	groups := request(http.MethodGet, "/api/v1/owner/groups?kind=special", "")
	if groups.Code != http.StatusOK || !strings.Contains(groups.Body.String(), "calendar_name") || strings.Contains(groups.Body.String(), "events-123") {
		t.Fatal("group list must expose the name without the internal DAV path")
	}
}

func davTestResponse(w http.ResponseWriter, href, props string) {
	w.WriteHeader(http.StatusMultiStatus)
	fmt.Fprintf(w, `<d:multistatus %s><d:response><d:href>%s</d:href><d:propstat><d:prop>%s</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`, davNamespace, href, props)
}

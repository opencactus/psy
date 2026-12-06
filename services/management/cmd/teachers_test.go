package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestVerifiedTeacherCabinetFollowsGroupAssignments(t *testing.T) {
	db := managementTestDB(t)
	app := &App{DB: db, SessionTTL: time.Hour}
	ctx := t.Context()
	staffID, teacherUser, groupA, groupB := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := db.Exec(ctx, `
		INSERT INTO management_users (id, email, password_hash, role)
		VALUES ($1, 'staff@example.test', 'hash', 'methodist'), ($2, 'teacher@example.test', 'hash', 'participant')
	`, staffID, teacherUser); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO management_groups (id, name) VALUES ($1, 'First'), ($2, 'Second')`, groupA, groupB); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO management_group_calendars (group_id, dav_path, name)
		VALUES ($1, '/first/', 'First schedule'), ($2, '/second/', 'Second schedule')
	`, groupA, groupB); err != nil {
		t.Fatal(err)
	}

	router := app.routes()
	open := func(id uuid.UUID) func(string, string, any, int) string {
		t.Helper()
		w := httptest.NewRecorder()
		if err := app.startSession(w, httptest.NewRequest(http.MethodGet, "/office/", nil), id.String()); err != nil {
			t.Fatal(err)
		}
		cookie := w.Result().Cookies()[0]
		var csrf string
		if err := db.QueryRow(ctx, "SELECT csrf FROM management_sessions WHERE token_hash = $1", hashSecret(cookie.Value)).Scan(&csrf); err != nil {
			t.Fatal(err)
		}
		return func(method, path string, body any, status int) string {
			t.Helper()
			payload, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(method, path, bytes.NewReader(payload))
			r.AddCookie(cookie)
			r.Header.Set("X-CSRF-Token", csrf)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != status {
				t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body)
			}
			return w.Body.String()
		}
	}
	staff, teacher := open(staffID), open(teacherUser)
	const staffPath = "/api/v1/owner/teachers"
	staff("GET", "/api/v1/owner/employees", nil, http.StatusForbidden)
	organization := staff("GET", "/office/?tab=organization&subtab=orders", nil, http.StatusOK)
	if !strings.Contains(organization, "Преподаватели") || strings.Contains(organization, "subtab=orders") || strings.Contains(organization, "subtab=employees") {
		t.Fatal("methodist organization navigation exposed another tab")
	}

	record := staffProfile{Name: "Преподаватель", Surname: "Иванов", Email: "teacher@example.test",
		YandexEmail: "teacher@yandex.test", GroupIDs: []uuid.UUID{groupA, groupB}}
	staff("POST", staffPath, record, http.StatusCreated)
	var profiles []staffProfile
	if err := json.Unmarshal([]byte(staff("GET", staffPath, nil, http.StatusOK)), &profiles); err != nil || len(profiles) != 1 || len(profiles[0].GroupIDs) != 2 {
		t.Fatal("teacher group assignments were not stored")
	}
	if me := teacher("GET", "/api/v1/me", nil, http.StatusOK); !strings.Contains(me, `"role":"participant"`) {
		t.Fatal("unconfirmed email inherited a teacher account")
	}
	if _, err := db.Exec(ctx, "UPDATE management_users SET email_confirmed_at = now() WHERE id = $1", teacherUser); err != nil {
		t.Fatal(err)
	}
	if me := teacher("GET", "/api/v1/me", nil, http.StatusOK); !strings.Contains(me, `"role":"teacher"`) {
		t.Fatal("the verified participant did not inherit their teacher account")
	}
	cabinet := teacher("GET", "/office/", nil, http.StatusOK)
	if !strings.Contains(cabinet, "Группы, которые я веду") || !strings.Contains(cabinet, "First schedule") ||
		!strings.Contains(cabinet, "Second schedule") || strings.Contains(cabinet, "tab=purchases") {
		t.Fatal("teacher cabinet did not show schedule links for both assigned groups")
	}
	teacher("GET", staffPath, nil, http.StatusForbidden)
	if groups := teacher("GET", "/api/v1/groups", nil, http.StatusOK); !strings.Contains(groups, groupA.String()) || !strings.Contains(groups, groupB.String()) {
		t.Fatal("teacher groups endpoint omitted one assignment")
	}
	if rows := staff("GET", "/api/v1/owner/groups/"+groupA.String()+"/teachers", nil, http.StatusOK); !strings.Contains(rows, record.Email) {
		t.Fatal("group teachers endpoint omitted the teacher")
	}

	record.GroupIDs = []uuid.UUID{groupB}
	staff("PATCH", staffPath+"/"+profiles[0].ID, record, http.StatusNoContent)
	if groups := teacher("GET", "/api/v1/groups", nil, http.StatusOK); strings.Contains(groups, groupA.String()) || !strings.Contains(groups, groupB.String()) {
		t.Fatal("teacher kept the removed group or lost the remaining group")
	}
	staff("DELETE", staffPath+"/"+profiles[0].ID, nil, http.StatusNoContent)
	if me := teacher("GET", "/api/v1/me", nil, http.StatusOK); !strings.Contains(me, `"role":"participant"`) {
		t.Fatal("a deleted teacher kept teacher permissions")
	}
}

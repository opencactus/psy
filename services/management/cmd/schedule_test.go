package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ical "github.com/emersion/go-ical"
	"github.com/google/uuid"

	"psy/pkg/api"
)

func TestCalendarEmailWaitsForCalendarAndQualifyingGroupPurchase(t *testing.T) {
	db := managementTestDB(t)
	app := &App{DB: db, InternalToken: "fixture-token"}
	ctx := t.Context()
	member, guest, group, service := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	fixtures := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO management_users (id, email, password_hash, role)
			VALUES ($1, 'member@example.test', 'hash', 'participant'), ($2, 'guest@example.test', 'hash', 'participant')`, []any{member, guest}},
		{`INSERT INTO management_groups (id, name) VALUES ($1, 'Group')`, []any{group}},
		{`INSERT INTO management_group_members (group_id, user_id) VALUES ($1, $2), ($1, $3)`, []any{group, member, guest}},
		{`UPDATE management_categories SET requires_calendar = true WHERE name = 'Сеанс'`, nil},
		{`INSERT INTO management_services (id, title, category_id) SELECT $1, name, id FROM management_categories WHERE name = 'Сеанс'`, []any{service}},
		{`INSERT INTO management_orders (id, user_id, service_id, service_title, service_price, status, refund_status)
			VALUES (gen_random_uuid(), $1, $3, 'Service', 100, 'SUCCESS', ''), (gen_random_uuid(), $2, $3, 'Service', 100, 'SUCCESS', 'succeeded')`, []any{member, guest, service}},
	}
	for _, fixture := range fixtures {
		if _, err := db.Exec(ctx, fixture.query, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}
	handler := app.routes()
	request := func(path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/internal/calendar/email"+path, nil)
		req.Header.Set("Authorization", "Bearer "+app.InternalToken)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("calendar email queue: got %d, want %d", w.Code, want)
		}
		return w
	}
	request("/claim", http.StatusNoContent)
	if _, err := db.Exec(ctx, `INSERT INTO management_group_calendars (group_id, dav_path, name) VALUES ($1, '/events-fixture/', 'Группа')`, group); err != nil {
		t.Fatal(err)
	}
	session := Session{Role: "participant", UserID: member.String()}
	app.loadScheduleLinks(ctx, &session)
	if len(session.Calendars) != 1 || session.Calendars[0].Name != "Группа" {
		t.Fatal("eligible participant's header does not include the group calendar")
	}
	refunded := Session{Role: "participant", UserID: guest.String()}
	app.loadScheduleLinks(ctx, &refunded)
	if len(refunded.Calendars) != 0 {
		t.Fatal("refunded participant received a calendar link")
	}
	var job api.GroupScheduleEmail
	if json.Unmarshal(request("/claim", http.StatusOK).Body.Bytes(), &job) != nil ||
		job.Email != "member@example.test" || api.GroupSchedulePath(job.Token) != session.Calendars[0].URL {
		t.Fatal("new calendar did not produce the same link for its eligible member and email")
	}
	request("/claim", http.StatusNoContent)
	request("/"+job.ID+"/sent", http.StatusNoContent)
	request("/claim", http.StatusNoContent)
}

func TestScheduleExpandsRecurringClassesAndKeepsAddressesPrivateInFeed(t *testing.T) {
	entry := strings.Join([]string{
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Test//RU",
		"BEGIN:VEVENT", "UID:series@example.test", "DTSTAMP:20261205T070000Z",
		"DTSTART:20261206T150000Z", "DTEND:20261206T160000Z", "RRULE:FREQ=DAILY;COUNT=3",
		"SUMMARY:Семинар", "ATTENDEE:mailto:private@example.test", "END:VEVENT",
		"BEGIN:VEVENT", "UID:series@example.test", "DTSTAMP:20261205T070000Z",
		"DTSTART:20261207T150000Z", "DTEND:20261207T160000Z", "RECURRENCE-ID:20261207T150000Z",
		"STATUS:CANCELLED", "END:VEVENT", "END:VCALENDAR", "",
	}, "\r\n")
	calendar, err := ical.NewDecoder(strings.NewReader(entry)).Decode()
	if err != nil {
		t.Fatal(err)
	}
	calendars := []*ical.Calendar{calendar}
	events := scheduleEvents(calendars, time.Date(2026, 12, 6, 0, 0, 0, 0, scheduleZone), time.Date(2026, 12, 9, 0, 0, 0, 0, scheduleZone))
	if len(events) != 2 || events[0].when() != "06.12.2026, 18:00 — 19:00" || events[1].Start.Day() != 8 {
		t.Fatalf("schedule omitted a recurrence or showed a cancellation: %+v", events)
	}
	feed, err := calendarSubscription("Группа", calendars)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(feed), "private@example.test") || !strings.Contains(string(feed), "RRULE:") {
		t.Fatal("subscription leaked attendee details or lost recurrence")
	}
}

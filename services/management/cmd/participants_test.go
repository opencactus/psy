package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParticipantGroupsAndPurchasedClass(t *testing.T) {
	db := managementTestDB(t)
	ctx := t.Context()
	app := &App{DB: db, MoodleURL: "https://learn.example/subdir"}
	firstClass, secondClass := uuid.New(), uuid.New()
	firstGroup, secondGroup := uuid.New(), uuid.New()
	flow := uuid.New()
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO management_classes (id,name,symbol) VALUES ($1,'Первый класс',''), ($2,'Второй класс','★')`, []any{firstClass, secondClass}},
		{`INSERT INTO management_flows (id) VALUES ($1)`, []any{flow}},
		{`INSERT INTO management_groups (id, flow_id, name, group_number) VALUES ($1,$3,'',1), ($2,$3,'Вторая',2)`, []any{firstGroup, secondGroup, flow}},
		{`INSERT INTO management_services (id, legacy_id, title, class_id)
		  VALUES (gen_random_uuid(),51,'Услуга первого класса',$1),
		         (gen_random_uuid(),52,'Услуга второго класса',$2),
		         (gen_random_uuid(),53,'Услуга без класса',NULL)`, []any{firstClass, secondClass}},
	} {
		if _, err := db.Exec(ctx, step.sql, step.args...); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method string, id string, input any, handler func(http.ResponseWriter, *http.Request), want int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(method, "/", bytes.NewReader(body))
		request.SetPathValue("id", id)
		response := httptest.NewRecorder()
		handler(response, request)
		if response.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, id, response.Code, want, response.Body)
		}
		return response
	}
	withoutSession := func(handler func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { handler(w, r, Session{}) }
	}
	response := call("POST", "", map[string]any{
		"email": "registered@example.test", "name": "Мария", "surname": "Соколова",
		"class_id": firstClass, "business_type": "client", "marathon_completed": true,
		"group_ids": []uuid.UUID{firstGroup}, "note": "Первичная запись",
	}, withoutSession(app.createOwnerParticipant), 201)
	var created struct{ ID string }
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id := created.ID
	response = call("GET", "", nil, withoutSession(app.ownerParticipants), 200)
	var initial []ownerParticipant
	if err := json.Unmarshal(response.Body.Bytes(), &initial); err != nil || len(initial) != 1 || initial[0].Note != "Первичная запись" {
		t.Fatal("creation did not save the participant note")
	}
	call("PATCH", id, map[string]any{"note": "Вторая встреча"}, withoutSession(app.updateOwnerParticipant), 200)
	call("PATCH", id, map[string]any{"group_ids": []uuid.UUID{firstGroup, secondGroup}, "business_type": "student"},
		withoutSession(app.updateOwnerParticipant), 200)
	call("PATCH", id, map[string]any{"group_ids": []uuid.UUID{uuid.New()}, "marathon_completed": false},
		withoutSession(app.updateOwnerParticipant), 409)

	paid := func(order uuid.UUID, service int, hours int) {
		t.Helper()
		at := time.Date(2026, 12, 1, hours, 0, 0, 0, time.UTC)
		call("POST", "", catalogOrderInput{ID: order.String(), AccountID: id, ServiceID: service,
			Price: "1000", CustomerEmail: "registered@example.test", PurchasedAt: &at}, app.catalogCreateOrder, 200)
	}
	firstOrder, lastOrder := uuid.New(), uuid.New()
	paid(firstOrder, 51, 10)
	paid(lastOrder, 52, 12)
	paid(uuid.New(), 51, 11)
	paid(firstOrder, 51, 10)
	paid(uuid.New(), 53, 14)

	if _, err := db.Exec(ctx, `UPDATE management_users SET moodle_user_id = 42 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	response = call("GET", "", nil, withoutSession(app.ownerParticipants), 200)
	var participants []ownerParticipant
	if err := json.Unmarshal(response.Body.Bytes(), &participants); err != nil || len(participants) != 1 {
		t.Fatalf("unexpected participants response: %s (%v)", response.Body, err)
	}
	participant := participants[0]
	if participant.ClassID != secondClass.String() || participant.ClassName != "Второй класс" || participant.ClassSymbol != "★" || participant.Note != "Вторая встреча" ||
		participant.BusinessType != "student" || !participant.MarathonCompleted || participant.GroupCount != 2 ||
		participant.MoodleProfileURL != "https://learn.example/subdir/user/profile.php?id=42" {
		t.Fatalf("unexpected participant: %#v", participant)
	}
	response = call("GET", id, nil, withoutSession(app.ownerParticipantGroups), 200)
	var groups []struct{ ID, Note string }
	if err := json.Unmarshal(response.Body.Bytes(), &groups); err != nil || len(groups) != 2 ||
		groups[0].ID != firstGroup.String() || groups[0].Note != "" || groups[1].ID != secondGroup.String() {
		t.Fatalf("unexpected groups response: %s (%v)", response.Body, err)
	}
}

func TestNewMoodleLoginFitsPasswordPolicy(t *testing.T) {
	username, password := newMoodleLogin()
	if !regexp.MustCompile(`^psy-[a-z2-7]{10}$`).MatchString(username) || !regexp.MustCompile(`^P[a-z2-7]{12}7$`).MatchString(password) {
		t.Fatal("generated credentials do not follow the expected format")
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"psy/pkg/api"
)

func TestDistributesBuyersToMatchingGroupTypes(t *testing.T) {
	db := managementTestDB(t)
	app := &App{DB: db}
	ctx := t.Context()
	member, client, flow, regular := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, fixture := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO management_users (id, email, password_hash, role)
			VALUES ($1, 'student@example.test', 'hash', 'participant'), ($2, 'client@example.test', 'hash', 'participant')`, []any{member, client}},
		{`INSERT INTO management_flows (id, number) VALUES ($1, 21)`, []any{flow}},
		{`INSERT INTO management_groups (id, flow_id, group_number) VALUES ($1, $2, 1)`, []any{regular, flow}},
		{`INSERT INTO management_services (id, title, category_id)
			SELECT gen_random_uuid(), name, id FROM management_categories WHERE name IN ('Курс','Сеанс')`, nil},
		{`INSERT INTO management_orders (id, user_id, service_id, service_title, service_price, status)
			SELECT gen_random_uuid(), $1::uuid, id, title, 100, 'SUCCESS' FROM management_services
			UNION ALL SELECT gen_random_uuid(), $2::uuid, id, title, 100, 'SUCCESS' FROM management_services WHERE title='Сеанс'`, []any{member, client}},
	} {
		if _, err := db.Exec(ctx, fixture.sql, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}
	type route func(http.ResponseWriter, *http.Request, Session)
	call := func(handler route, path, queue string, data any, status int) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest("POST", path, bytes.NewReader(payload)).WithContext(ctx)
		if group, ok := data.(map[string]string); ok {
			request.SetPathValue("id", group["id"])
		}
		request.SetPathValue("queue", queue)
		recorder := httptest.NewRecorder()
		handler(recorder, request, Session{Role: "owner"})
		if recorder.Code != status {
			t.Fatalf("got %d, want %d: %s", recorder.Code, status, recorder.Body)
		}
		return recorder
	}
	checkCounts := func(students, clients int) {
		t.Helper()
		var result map[string]int
		response := call(app.distributionCounts, "/", "", nil, 200)
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result["students"] != students || result["clients"] != clients {
			t.Fatalf("wrong counts: %s", response.Body)
		}
	}
	checkCounts(1, 2)
	created := call(app.createSpecialGroup, "/", "", map[string]string{"name": "Клиенты декабря"}, 201)
	var special struct{ ID string }
	if err := json.Unmarshal(created.Body.Bytes(), &special); err != nil || !api.ValidTransactionID(special.ID) {
		t.Fatalf("invalid group response: %s", created.Body)
	}

	assign := func(account uuid.UUID, queue, group string, status int) {
		t.Helper()
		call(app.assignGroupMember, "/", "", map[string]string{"id": group, "user_id": account.String(), "queue": queue}, status)
	}
	assign(member, "students", special.ID, 400)
	assign(client, "clients", regular.String(), 400)
	assign(member, "students", regular.String(), 201)
	checkCounts(0, 2)
	assign(member, "clients", special.ID, 201)
	checkCounts(0, 1)

	for _, test := range []struct{ queue, expected string }{{"students", "[]"}, {"clients", "client@example.test"}} {
		r := call(app.ownerNewcomers, "/", test.queue, nil, 200)
		if !bytes.Contains(r.Body.Bytes(), []byte(test.expected)) {
			t.Fatalf("wrong %s queue: %s", test.queue, r.Body)
		}
	}
	var job api.TelemostChatJob
	w := httptest.NewRecorder()
	app.claimTelemostChat(w, httptest.NewRequest("POST", "/", nil).WithContext(ctx))
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &job) != nil || job.GroupName != "Клиенты декабря" || job.GroupID != special.ID {
		t.Fatalf("wrong special group chat job: %s", w.Body)
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
)

type testEntry struct {
	jetstream.KeyValueEntry
	data []byte
}

func (e testEntry) Value() []byte { return e.data }

type testReceipts struct {
	jetstream.KeyValue
	data map[string][]byte
}

func (kv *testReceipts) Get(_ context.Context, key string) (jetstream.KeyValueEntry, error) {
	data, ok := kv.data[key]
	if !ok {
		return nil, jetstream.ErrKeyNotFound
	}
	return testEntry{data: data}, nil
}
func (kv *testReceipts) Put(_ context.Context, key string, data []byte) (uint64, error) {
	kv.data[key] = append([]byte(nil), data...)
	return 1, nil
}

type testPublisher struct {
	jetstream.Publisher
	publish func(string, []byte) error
}

func (p testPublisher) Publish(_ context.Context, subject string, data []byte, _ ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	return nil, p.publish(subject, data)
}

func TestProvisioningPublishesAccessAfterEnrollment(t *testing.T) {
	const accountID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const orderID = "11111111-1111-4111-8111-111111111111"
	const username = "psy-gkprwaw26c"
	const password = "test-generated-credential"
	const email = "registered@example.com"
	const binding = "psy-random-bound-id"
	var created atomic.Int32
	var enrolled atomic.Int32
	var bound atomic.Int32
	var ready atomic.Int32
	var enrolmentFails atomic.Bool
	var bindingFails atomic.Bool
	enrolmentFails.Store(true)
	bindingFails.Store(true)
	moodle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "learn.example" || r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Error("public Moodle host or scheme missing")
		}
		r.ParseForm()
		if r.Form.Get("wstoken") != "private-token" {
			t.Error("token missing")
		}
		switch r.Form.Get("wsfunction") {
		case "core_user_get_users_by_field":
			if r.Form.Get("field") != "idnumber" || r.Form.Get("values[0]") != binding {
				t.Error("Moodle lookup was not scoped to the account binding")
			}
			if created.Load() > 0 {
				fmt.Fprintf(w, `[{"id":42,"idnumber":%q}]`, binding)
			} else {
				fmt.Fprint(w, "[]")
			}
		case "core_user_create_users":
			if r.Form.Get("users[0][email]") != email ||
				r.Form.Get("users[0][username]") != username ||
				r.Form.Get("users[0][password]") != password ||
				r.Form.Get("users[0][idnumber]") != binding ||
				r.Form.Get("users[0][maildisplay]") != "0" ||
				r.Form.Get("users[0][auth]") != "manual" {
				t.Error("Moodle account not bound to the reserved platform credentials")
			}
			created.Add(1)
			fmt.Fprintf(w, `[{"id":42,"username":%q}]`, username)
		case "enrol_manual_enrol_users":
			if r.Form.Get("enrolments[0][userid]") != "42" || r.Form.Get("enrolments[0][courseid]") != "2" {
				t.Error("wrong user or course")
			}
			enrolled.Add(1)
			if enrolmentFails.Load() {
				fmt.Fprint(w, `{"exception":"moodle_exception","message":"private-token"}`)
			} else {
				fmt.Fprint(w, "null")
			}
		default:
			t.Error("unexpected Moodle operation")
		}
	}))
	defer moodle.Close()

	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/items/services/7":
			fmt.Fprint(w, `{"data":{"id":7,"access":[{"courses_id":{"name":"Site","moodle_course_id":1}},{"courses_id":{"name":"Course","moodle_course_id":2}}]}}`)
		case "/internal/moodle/orders/" + orderID + "/account":
			var input struct {
				AccountID    string `json:"account_id"`
				MoodleUserID int    `json:"moodle_user_id"`
				Ready        bool   `json:"ready"`
			}
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer management-token" ||
				json.NewDecoder(r.Body).Decode(&input) != nil || input.AccountID != accountID {
				t.Error("credential request not scoped to the paid order and account")
			}
			if input.MoodleUserID != 0 {
				if input.MoodleUserID != 42 {
					t.Error("unexpected Moodle account binding")
				}
				if bindingFails.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if input.Ready {
					ready.Add(1)
				}
				bound.Store(int32(input.MoodleUserID))
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if bound.Load() > 0 {
				fmt.Fprintf(w, `{"username":%q,"moodle_user_id":%d,"email":%q,"name":"First"}`, username, bound.Load(), email)
				return
			}
			fmt.Fprintf(w, `{"username":%q,"password":%q,"email":%q,"binding":%q,"name":"First","surname":"Last"}`,
				username, password, email, binding)
		default:
			t.Error("unexpected management operation")
			http.NotFound(w, r)
		}
	}))
	defer management.Close()

	receipts := &testReceipts{data: map[string][]byte{}}
	var published int
	publisher := testPublisher{publish: func(subject string, data []byte) error {
		published++
		var event api.MoodleProvisionSuccessEvent
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		if ready.Load() == 0 || subject != api.MoodleProvisionSuccessSubject ||
			event.TransactionID != orderID || event.CustomerEmail != email || event.CustomerName != "First" ||
			len(event.CourseNames) != 1 || event.CourseNames[0] != "Course" ||
			strings.Contains(string(data), password) || strings.Contains(string(data), username) {
			t.Fatal("event sent before access was ready, sent to the wrong recipient, or contains credentials")
		}
		if published == 1 {
			return errors.New("publication interrupted")
		}
		return nil
	}}
	app := &ProvisionApp{ManagementURL: management.URL, ManagementToken: "management-token", MoodleURL: moodle.URL, MoodlePublicURL: "https://learn.example", MoodleToken: "private-token", HTTPClient: moodle.Client(), Receipts: receipts, Publisher: publisher}
	event := api.PaymentSuccessEvent{TransactionID: orderID, AccountID: accountID, ServiceID: 7, CustomerEmail: "unverified@example.com", Status: "SUCCESS"}
	data, _ := json.Marshal(event)
	if err := app.handlePaymentSuccess(context.Background(), data); err == nil || enrolled.Load() != 0 {
		t.Fatal("Moodle account was not reserved before enrollment")
	}
	bindingFails.Store(false)
	err := app.handlePaymentSuccess(context.Background(), data)
	if err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatal("failed enrollment was not handled safely")
	}
	if ready.Load() != 0 || len(receipts.data) != 0 || published != 0 {
		t.Fatal("failed enrollment exposed the credentials")
	}
	enrolmentFails.Store(false)
	if err := app.handlePaymentSuccess(context.Background(), data); err == nil || len(receipts.data) != 0 {
		t.Fatal("interrupted publication prevented a retry")
	}
	if err := app.handlePaymentSuccess(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	if err := app.handlePaymentSuccess(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	if created.Load() != 1 || enrolled.Load() != 3 || ready.Load() != 2 || published != 2 {
		t.Fatal("retry did not reuse the reserved Moodle account")
	}
	if got := string(receipts.data["order."+orderID]); got != `{"done":true}` {
		t.Fatalf("unexpected completion receipt %q", got)
	}
}

func TestExistingMoodleUserMustMatchReservedUsername(t *testing.T) {
	moodle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("wsfunction") != "core_user_get_users_by_field" || r.Form.Get("field") != "idnumber" {
			t.Error("unexpected lookup")
		}
		fmt.Fprintf(w, `[{"id":42,"username":"another.user","idnumber":%q}]`, r.Form.Get("values[0]"))
	}))
	defer moodle.Close()

	app := &ProvisionApp{MoodleURL: moodle.URL, MoodlePublicURL: "https://learn.example", HTTPClient: moodle.Client()}
	if _, err := app.ensureMoodleUser(t.Context(), reservedMoodleAccount{Username: "psy-account-id", Binding: "psy-test"}); err == nil {
		t.Fatal("unrelated Moodle user claimed")
	}
}

func TestMalformedMoodleEnrolmentIsAnError(t *testing.T) {
	for _, body := range []string{`{}`, `[]`, `garbage`, `{"exception":"invalid_parameter_exception","message":"password=secret"}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
			defer server.Close()
			app := &ProvisionApp{MoodleURL: server.URL, MoodlePublicURL: "https://learn.example", HTTPClient: server.Client()}
			err := app.enrolMoodleUser(context.Background(), 1, 2)
			if err == nil {
				t.Fatal("invalid response accepted")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatal("response body leaked")
			}
		})
	}
}

func TestMoodleReleasesOnlyThePreviouslyLinkedDeletedAccount(t *testing.T) {
	const former = "psy-original-binding"
	const current = "psy-new-binding"
	var updated atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		switch r.Form.Get("wsfunction") {
		case "core_user_get_users_by_field":
			switch r.Form.Get("values[0]") {
			case current:
				fmt.Fprint(w, "[]")
			case former:
				fmt.Fprint(w, `[{"id":42,"idnumber":"psy-original-binding","username":"psy-old-user"}]`)
			default:
				t.Error("looked up a Moodle user without a stored binding")
			}
		case "core_user_update_users":
			if r.Form.Get("users[0][id]") != "42" || r.Form.Get("users[0][suspended]") != "1" ||
				!strings.HasSuffix(r.Form.Get("users[0][email]"), "@example.invalid") {
				t.Error("wrong account was retired")
			}
			updated.Store(true)
			fmt.Fprint(w, `{"warnings":[]}`)
		case "core_user_create_users":
			if !updated.Load() || r.Form.Get("users[0][email]") != "buyer@example.com" {
				t.Error("new account was created before the registered email was released")
			}
			fmt.Fprint(w, `[{"id":43,"username":"psy-new-user"}]`)
		default:
			t.Error("unexpected Moodle operation")
		}
	}))
	defer server.Close()
	app := &ProvisionApp{MoodleURL: server.URL, MoodlePublicURL: "https://moodle.example", HTTPClient: server.Client()}
	user, err := app.ensureMoodleUser(t.Context(), reservedMoodleAccount{
		Binding: current, Username: "psy-new-user", Email: "buyer@example.com",
		Retired: []retiredMoodleAccount{{Binding: former, Username: "psy-old-user", UserID: 42}},
	})
	if err != nil || user.ID != 43 || !updated.Load() {
		t.Fatalf("re-registered account was not created: %v", err)
	}
}

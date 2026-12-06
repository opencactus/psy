package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"
)

type testPublisher struct {
	jetstream.JetStream
	fail   bool
	events [][]byte
}

func (p *testPublisher) Publish(_ context.Context, _ string, data []byte, _ ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	if p.fail {
		return nil, errors.New("broker unavailable")
	}
	p.events = append(p.events, append([]byte(nil), data...))
	return &jetstream.PubAck{}, nil
}

func testDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	connection := os.Getenv("TEST_DATABASE_URL")
	if connection == "" {
		t.Skip("set TEST_DATABASE_URL to an isolated PostgreSQL database")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+name); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(connection)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = name
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, err := admin.Exec(ctx, `DROP SCHEMA `+name+` CASCADE`)
		admin.Close()
		if err != nil {
			t.Error(err)
		}
	})
	for range 2 {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func seedOrder(t *testing.T, db *pgxpool.Pool) (string, string) {
	t.Helper()
	id, key := uuid.NewString(), uuid.NewString()
	_, err := db.Exec(context.Background(), `
		INSERT INTO orders (
		    id,
		    service_id,
		    customer_email,
		    customer_name,
		    customer_surname,
		    amount,
		    idempotency_key,
		    service_title,
		    return_url
		)
		VALUES ($1, 7, 'buyer@example.com', 'First', 'Last', 1200, $2, 'Course', $3)
	`, id, key, "https://site.example/?order_id="+id)
	if err != nil {
		t.Fatal(err)
	}
	return id, key
}

func TestFetchServiceRetriesPublicCatalogAfterUnauthorized(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"id":7,"title":"Course","price":1200}}`)
	}))
	defer server.Close()
	app := &PaymentApp{ManagementURL: server.URL, ManagementToken: "stale-token", HTTPClient: server.Client()}
	service, err := app.fetchService(context.Background(), 7)
	if err != nil || service.ID != 7 || service.Price != 1200 || requests != 2 {
		t.Fatalf("service=%+v requests=%d err=%v", service, requests, err)
	}
}

func TestWebhookPersistsJobsAndRetriesDelivery(t *testing.T) {
	db := testDatabase(t)
	id, _ := seedOrder(t, db)
	paymentID := uuid.NewString()
	payment := ProviderPayment{ID: paymentID, Status: "succeeded", Amount: Amount{"1200.00", "RUB"}, Metadata: map[string]string{"order_id": id}}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "shop" || pass != "secret" {
			t.Error("provider authentication missing")
		}
		if r.URL.Path != "/payments/"+paymentID {
			t.Errorf("unexpected verification path %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(payment)
	}))
	defer provider.Close()
	managementExists := false
	writes := 0
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if !managementExists {
				w.WriteHeader(http.StatusNotFound)
			}
			return
		}
		writes++
		managementExists = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer management.Close()
	publisher := &testPublisher{fail: true}
	app := &PaymentApp{DB: db, ProviderURL: provider.URL, HTTPClient: provider.Client(), ShopID: "shop", SecretKey: "secret", JetStream: publisher, ManagementURL: management.URL}
	for range 2 {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/payment/webhook", strings.NewReader(`{"event":"payment.succeeded","object":{"id":"`+paymentID+`"}}`))
		response := httptest.NewRecorder()
		app.routes().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("webhook status %d: %s", response.Code, response.Body.String())
		}
	}
	var status string
	var count int
	db.QueryRow(context.Background(), `
		SELECT status::text
		FROM orders
		WHERE id = $1
	`, id).Scan(&status)
	db.QueryRow(context.Background(), `
		SELECT count(*)
		FROM payment_outbox
	`).Scan(&count)
	if status != "SUCCESS" || count != 2 {
		t.Fatalf("status=%s jobs=%d", status, count)
	}
	for range 2 {
		if _, err := app.deliverNext(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	db.QueryRow(context.Background(), `
		SELECT count(*)
		FROM payment_outbox
		WHERE delivered_at IS NULL
	`).Scan(&count)
	if count != 1 || writes != 1 {
		t.Fatalf("pending=%d management writes=%d", count, writes)
	}
	publisher.fail = false
	db.Exec(context.Background(), `
		UPDATE payment_outbox
		SET next_attempt_at = now()
	`)
	if _, err := app.deliverNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(publisher.events) != 1 {
		t.Fatalf("published %d events", len(publisher.events))
	}
	var event map[string]any
	json.Unmarshal(publisher.events[0], &event)
	if event["customer_surname"] != "Last" {
		t.Fatal("surname lost")
	}
	db.QueryRow(context.Background(), `
		SELECT count(*)
		FROM payment_outbox
		WHERE delivered_at IS NULL
		    OR payload != '{}'::jsonb
	`).Scan(&count)
	if count != 0 {
		t.Fatal("delivery receipt or payload cleanup missing")
	}
}

func TestPaymentAndOutboxAreAtomic(t *testing.T) {
	db := testDatabase(t)
	id, _ := seedOrder(t, db)
	_, err := db.Exec(context.Background(), `
		CREATE FUNCTION reject_outbox() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'outbox unavailable'; END $$;
		CREATE TRIGGER reject_outbox BEFORE
		INSERT ON payment_outbox
		FOR EACH ROW EXECUTE FUNCTION reject_outbox()
	`)
	if err != nil {
		t.Fatal(err)
	}
	app := &PaymentApp{DB: db}
	err = app.recordPayment(context.Background(), ProviderPayment{ID: uuid.NewString(), Status: "succeeded", Amount: Amount{"1200.00", "RUB"}, Metadata: map[string]string{"order_id": id}})
	if err == nil {
		t.Fatal("expected durable storage failure")
	}
	var status string
	if err := db.QueryRow(context.Background(), `
		SELECT status::text
		FROM orders
		WHERE id = $1
	`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "PENDING" {
		t.Fatalf("payment was committed without its outbox: %s", status)
	}
}

func TestPaymentVerificationRejectsMismatchesAndRecordsCancellation(t *testing.T) {
	db := testDatabase(t)
	id, _ := seedOrder(t, db)
	app := &PaymentApp{DB: db}
	payment := ProviderPayment{ID: uuid.NewString(), Status: "succeeded", Amount: Amount{"1.00", "RUB"}, Metadata: map[string]string{"order_id": id}}
	if err := app.recordPayment(context.Background(), payment); err == nil {
		t.Fatal("underpayment accepted")
	}
	payment.Amount = Amount{"1200.00", "USD"}
	if err := app.recordPayment(context.Background(), payment); err == nil {
		t.Fatal("wrong currency accepted")
	}
	payment.Amount.Currency = "RUB"
	payment.Status = "canceled"
	if err := app.recordPayment(context.Background(), payment); err != nil {
		t.Fatal(err)
	}
	var status string
	db.QueryRow(context.Background(), `
		SELECT status::text
		FROM orders
		WHERE id = $1
	`, id).Scan(&status)
	if status != "CANCELED" {
		t.Fatalf("status=%s", status)
	}
	payment.ID = uuid.NewString()
	if err := app.recordPayment(context.Background(), payment); err == nil {
		t.Fatal("unrelated payment accepted")
	}
}

func TestCheckoutRetryPreservesProviderRequest(t *testing.T) {
	db := testDatabase(t)
	key := uuid.NewString()
	managementCalls := 0
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		managementCalls++
		io.WriteString(w, `{"data":{"id":7,"title":"Course","price":1200}}`)
	}))
	defer management.Close()
	calls := 0
	var first string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		data, _ := io.ReadAll(r.Body)
		if r.Header.Get("Idempotence-Key") != key {
			t.Error("idempotency key changed")
		}
		if calls == 1 {
			first = string(data)
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		if first != string(data) {
			t.Error("retry changed provider payload")
		}
		json.NewEncoder(w).Encode(map[string]any{"id": uuid.NewString(), "confirmation": map[string]string{"confirmation_url": "https://payments.example/confirm"}})
	}))
	defer provider.Close()
	app := &PaymentApp{DB: db, URL: "https://site.example", ManagementURL: management.URL, ProviderURL: provider.URL, HTTPClient: provider.Client()}
	request := CreatePaymentRequest{ServiceID: 7, IdempotencyKey: key, CustomerEmail: "buyer@example.com", CustomerName: "First", CustomerSurname: "Last"}
	if _, err := app.processPayment(context.Background(), request); err == nil {
		t.Fatal("expected provider failure")
	}
	var id string
	if err := db.QueryRow(context.Background(), `
		SELECT id::text
		FROM orders
		WHERE idempotency_key = $1
	`, key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	app.URL = "https://moved.example"
	for range 2 {
		result, err := app.processPayment(context.Background(), request)
		if err != nil || result != "https://payments.example/confirm" {
			t.Fatalf("url=%s error=%v", result, err)
		}
	}
	if managementCalls != 1 {
		t.Fatalf("catalog fetched %d times", managementCalls)
	}
	if calls != 2 {
		t.Fatalf("provider called %d times", calls)
	}
	request.CustomerSurname = "Other"
	if _, err := app.processPayment(context.Background(), request); !errors.Is(err, errConflict) {
		t.Fatalf("idempotency conflict: %v", err)
	}
	var count int
	db.QueryRow(context.Background(), `
		SELECT count(*)
		FROM orders
		WHERE id = $1
	`, id).Scan(&count)
	if count != 1 {
		t.Fatal("retry created a second order")
	}
}

func TestCheckoutAndPaidEventUseAuthenticatedAccount(t *testing.T) {
	db := testDatabase(t)
	accountID := uuid.NewString()
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me":
			if cookie, err := r.Cookie("management_session"); err != nil || cookie.Value != "active-session" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(managementSession{ID: accountID, Email: "buyer@example.com", Name: "First", Surname: "Last"})
		case "/items/services/7":
			io.WriteString(w, `{"data":{"id":7,"title":"Course","price":1200}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer management.Close()
	paymentID := uuid.NewString()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"id": paymentID, "confirmation": map[string]string{"confirmation_url": "https://payments.example/confirm"}})
	}))
	defer provider.Close()
	app := &PaymentApp{DB: db, URL: "https://site.example", ManagementURL: management.URL, ProviderURL: provider.URL, HTTPClient: provider.Client()}
	key := uuid.NewString()
	form := url.Values{
		"service_id": {"7"}, "idempotency_key": {key},
		"customer_email": {"spoof@example.com"}, "customer_name": {"Spoof"}, "customer_surname": {"Spoof"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/payment/checkout", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	request.AddCookie(&http.Cookie{Name: "management_session", Value: "active-session"})
	response := httptest.NewRecorder()
	app.checkoutHandler(response, request)
	if response.Code != http.StatusOK || response.Header().Get("HX-Redirect") != "https://payments.example/confirm" {
		t.Fatalf("checkout status=%d body=%q", response.Code, response.Body.String())
	}
	order, err := scanOrder(db.QueryRow(t.Context(), `SELECT `+orderColumns+` FROM orders WHERE idempotency_key = $1`, key))
	if err != nil || order.AccountID != accountID || order.CustomerEmail != "buyer@example.com" ||
		order.CustomerName != "First" || order.CustomerSurname != "Last" {
		t.Fatalf("checkout identity: %+v, error: %v", order, err)
	}
	if err := app.recordPayment(t.Context(), ProviderPayment{ID: paymentID, Status: "succeeded", Amount: Amount{"1200.00", "RUB"}, Metadata: map[string]string{"order_id": order.ID}}); err != nil {
		t.Fatal(err)
	}
	var bound int
	err = db.QueryRow(t.Context(), `SELECT count(*) FROM payment_outbox WHERE order_id = $1 AND payload->>'account_id' = $2`, order.ID, accountID).Scan(&bound)
	if err != nil || bound != 2 {
		t.Fatalf("outbox entries bound to account: %d (%v)", bound, err)
	}
}

func TestWebhookReturnsRetryableErrorWhenVerificationFails(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "unavailable", 503) }))
	defer provider.Close()
	app := &PaymentApp{ProviderURL: provider.URL, HTTPClient: &http.Client{Timeout: time.Second}}
	response := httptest.NewRecorder()
	app.webhookHandler(response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"event":"payment.succeeded","object":{"id":"`+uuid.NewString()+`"}}`)))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d", response.Code)
	}
}

func TestAmountCents(t *testing.T) {
	for _, value := range []string{"-1.00", "1.001", "1e3", "NaN", "1.", "", "+1", "9999999999.00"} {
		if _, err := amountCents(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
	for _, value := range []string{"1200", "1200.0", "1200.00"} {
		actual, err := amountCents(value)
		if err != nil || actual != 120000 {
			t.Errorf("amount %q: %d %v", value, actual, err)
		}
	}
}

func TestCategoryCanDisableRepeatPurchase(t *testing.T) {
	db := testDatabase(t)
	var allowRepeat atomic.Bool
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"id": 7, "title": "Услуга", "price": 100, "allow_repeat_purchase": allowRepeat.Load(),
		}})
	}))
	defer management.Close()
	app := &PaymentApp{DB: db, URL: "https://site.example", ManagementURL: management.URL, HTTPClient: management.Client()}
	request := CreatePaymentRequest{
		ServiceID: 7, AccountID: uuid.NewString(), CustomerEmail: "buyer@example.com",
		CustomerName: "First", CustomerSurname: "Last", IdempotencyKey: uuid.NewString(),
	}
	first, err := app.findOrCreateOrder(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	request.IdempotencyKey = uuid.NewString()
	pending, err := app.findOrCreateOrder(t.Context(), request)
	if err != nil || pending.ID != first.ID {
		t.Fatal("found a second pending checkout for a one-time service")
	}
	if _, err := db.Exec(t.Context(), "UPDATE orders SET status='SUCCESS' WHERE id=$1", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.findOrCreateOrder(t.Context(), request); !errors.Is(err, errRepeatPurchase) {
		t.Fatalf("completed purchase did not block a new checkout: %v", err)
	}
	allowRepeat.Store(true)
	second, err := app.findOrCreateOrder(t.Context(), request)
	if err != nil || second.ID == first.ID {
		t.Fatalf("category did not allow a new checkout: %v", err)
	}
}

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"psy/pkg/api"
)

func TestRegistrationRequiresAgeConfirmation(t *testing.T) {
	handler := (&App{}).routes()
	form := httptest.NewRecorder()
	handler.ServeHTTP(form, httptest.NewRequest(http.MethodGet, "/office/register", nil))
	if !strings.Contains(form.Body.String(), `name="age_confirmed" type="checkbox" value="yes" required`) {
		t.Fatal("registration form must require age confirmation")
	}

	fields := url.Values{"name": {"Ирина"}, "surname": {"Иванова"}, "email": {"new@example.com"}, "password": {"password-example"}}
	request := registrationRequest(fields)
	request.URL.RawQuery = "age_confirmed=yes"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "исполнилось 18 лет") || len(response.Result().Cookies()) != 0 {
		t.Fatalf("missing age confirmation produced HTTP %d or failed to explain the error", response.Code)
	}

	request = registrationRequest(fields)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("cross-site registration produced HTTP %d", response.Code)
	}
}

func TestRegistrationCreatesSessionAndRejectsDuplicateAccount(t *testing.T) {
	db := managementTestDB(t)
	ctx := t.Context()

	app := &App{DB: db, Secure: true, SessionTTL: time.Hour, InternalToken: "fixture-internal-token"}
	handler := app.routes()
	fields := url.Values{"name": {"Ирина"}, "surname": {"Иванова"}, "email": {"New@Example.com"}, "password": {"password-example"}, "age_confirmed": {"yes"}}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, registrationRequest(fields))
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/office/register/verify" {
		t.Fatalf("signup produced HTTP %d or skipped email verification", response.Code)
	}
	pending := response.Result().Cookies()
	if len(pending) != 1 || pending[0].Name != registrationCookie || !pending[0].HttpOnly || !pending[0].Secure {
		t.Fatal("signup did not issue just a secure registration cookie")
	}
	var existing int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM management_users").Scan(&existing); err != nil || existing != 0 {
		t.Fatal("signup created an account without email verification")
	}

	if _, err := db.Exec(ctx, "UPDATE management_homepage SET page_title = 'Тестовая организация' WHERE id = true"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	brand, err := api.FetchJSON[map[string]string](ctx, server.Client(), server.URL+"/internal/email/brand", app.InternalToken)
	if err != nil || brand["name"] != "Тестовая организация" {
		t.Fatal("notification could not read the configured organization name")
	}

	claim := httptest.NewRequest(http.MethodPost, "/internal/registration/email/claim", nil)
	mail := httptest.NewRecorder()
	handler.ServeHTTP(mail, claim)
	if mail.Code != http.StatusForbidden {
		t.Fatal("email queue exposed a code without internal authorization")
	}
	claim.Header.Set("Authorization", "Bearer "+app.InternalToken)
	mail = httptest.NewRecorder()
	handler.ServeHTTP(mail, claim)
	var job map[string]string
	if mail.Code != http.StatusOK || json.Unmarshal(mail.Body.Bytes(), &job) != nil || len(job["code"]) != 8 || job["email"] != "new@example.com" {
		t.Fatal("email delivery did not receive the registration code")
	}
	wrong := "00000000"
	if wrong == job["code"] {
		wrong = "11111111"
	}
	verify := func(code string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/office/register/verify", strings.NewReader(url.Values{"code": {code}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, req)
		return result
	}
	if got := verify(job["code"], nil).Code; got != http.StatusGone {
		t.Fatalf("verified email code without the registration cookie: HTTP %d", got)
	}
	if got := verify(wrong, pending[0]).Code; got != http.StatusBadRequest {
		t.Fatalf("wrong email code: HTTP %d", got)
	}
	response = verify(job["code"], pending[0])
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/" {
		t.Fatalf("verification produced HTTP %d or failed to redirect to the home page", response.Code)
	}
	cookies := response.Result().Cookies()
	if len(cookies) != 2 || cookies[0].Name != registrationCookie || cookies[0].MaxAge != -1 {
		t.Fatal("confirmation did not replace the registration cookie with a session")
	}
	session := cookies[1]
	if got := verify(job["code"], pending[0]).Code; got != http.StatusGone {
		t.Fatalf("verification code replay: HTTP %d", got)
	}
	if session.Name != "management_session" || session.Value == "" || !session.Secure || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode {
		t.Fatal("registration did not issue a secure session cookie")
	}

	me := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	me.AddCookie(session)
	profile := httptest.NewRecorder()
	handler.ServeHTTP(profile, me)
	var participant map[string]string
	if profile.Code != http.StatusOK || json.Unmarshal(profile.Body.Bytes(), &participant) != nil ||
		participant["email"] != "new@example.com" || participant["name"] != "Ирина" || participant["surname"] != "Иванова" {
		t.Fatal("registration session did not open the new participant's account")
	}

	fields.Set("email", "new@example.com")
	fields.Set("name", "Другое имя")
	fields.Set("password", "different-password")
	duplicate := httptest.NewRecorder()
	handler.ServeHTTP(duplicate, registrationRequest(fields))
	if duplicate.Code != http.StatusConflict || len(duplicate.Result().Cookies()) != 0 {
		t.Fatal("duplicate registration issued a session or failed to report a conflict")
	}

	var name string
	var confirmed bool
	var sessions int
	err = db.QueryRow(ctx, `
		SELECT u.name, u.age_confirmed_at IS NOT NULL AND u.email_confirmed_at IS NOT NULL,
			(SELECT count(*) FROM management_sessions s WHERE s.user_id = u.id)
		FROM management_users u WHERE u.email = $1
	`, "new@example.com").Scan(&name, &confirmed, &sessions)
	if err != nil || name != "Ирина" || !confirmed || sessions != 1 {
		t.Fatal("registration did not preserve the original account, age confirmation, and session")
	}
}

func registrationRequest(fields url.Values) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/office/register", strings.NewReader(fields.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request
}

func managementTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	namespace := "management_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+namespace); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(dropCtx, "DROP SCHEMA "+namespace+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = namespace
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	return db
}

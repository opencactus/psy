package main

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMoodlePasswordVaultBindsPasswordToAccount(t *testing.T) {
	vault, err := newMoodlePasswordVault(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	const password = "a Moodle password"
	first, err := vault.seal("account-1", password)
	if err != nil {
		t.Fatal(err)
	}
	second, err := vault.seal("account-1", password)
	if err != nil || first == second || first == password {
		t.Fatal("encryption did not use a unique nonce")
	}
	if decoded, err := vault.open("account-1", first); err != nil || decoded != password {
		t.Fatal("valid credential did not decrypt")
	}
	if _, err := vault.open("account-2", first); err == nil {
		t.Fatal("credential accepted for a different account")
	}
}

func TestMoodleCredentialProvisioningCannotUseDemoAuth(t *testing.T) {
	app := &App{DemoAuth: true}
	router := app.routes()
	request := httptest.NewRequest(http.MethodPost, "/internal/moodle/orders/11111111-1111-4111-8111-111111111111/account", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("received %d without configured internal token", response.Code)
	}
}

func TestChangeMoodlePasswordUsesPrivateBindingWhenUsernameIsHidden(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.FormValue("wsfunction") {
		case "core_user_get_users_by_field":
			if r.FormValue("field") != "idnumber" {
				t.Error("lookup did not use Moodle binding")
			}
			_, _ = io.WriteString(w, `[{"id":42,"idnumber":"psy-test-binding"}]`)
		case "core_user_update_users":
			if r.FormValue("users[0][id]") != "42" || r.FormValue("users[0][password]") != "PexampleSafe7" {
				t.Error("Moodle password update did not target the verified user")
			}
			_, _ = io.WriteString(w, `{"warnings":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := &App{MoodleInternalURL: server.URL, MoodleURL: server.URL, MoodleToken: "test"}
	if err := app.changeMoodlePassword(t.Context(), 42, "psy-test-binding", "psy-test", "PexampleSafe7"); err != nil {
		t.Fatal(err)
	}
	if err := app.changeMoodlePassword(t.Context(), 42, "psy-different", "psy-test", "PexampleSafe7"); err == nil {
		t.Fatal("password update accepted a different private binding")
	}
}

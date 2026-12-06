package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"psy/pkg/api"
)

type moodlePasswordVault struct {
	cipher.AEAD
}

func newMoodlePasswordVault(encoded string) (*moodlePasswordVault, error) {
	if encoded == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errors.New("MOODLE_CREDENTIALS_KEY must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &moodlePasswordVault{aead}, nil
}

func (vault *moodlePasswordVault) seal(accountID, password string) (string, error) {
	nonce := make([]byte, vault.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(vault.Seal(nonce, nonce, []byte(password), []byte(accountID))), nil
}

func (vault *moodlePasswordVault) open(accountID, ciphertext string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(ciphertext)
	if err != nil || len(raw) < vault.NonceSize()+vault.Overhead() {
		return "", errors.New("invalid stored Moodle credential")
	}
	password, err := vault.Open(nil, raw[:vault.NonceSize()], raw[vault.NonceSize():], []byte(accountID))
	if err != nil {
		return "", errors.New("could not unlock stored Moodle credential")
	}
	return string(password), nil
}

// A paid order and its authenticated owner are the only inputs to provisioning.
func (app *App) prepareMoodleAccount(w http.ResponseWriter, r *http.Request) {
	if app.InternalToken == "" ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+app.InternalToken)) != 1 {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if app.MoodleCredentials == nil {
		http.Error(w, "Moodle credentials unavailable", http.StatusServiceUnavailable)
		return
	}

	var input struct {
		AccountID    uuid.UUID `json:"account_id"`
		MoodleUserID int       `json:"moodle_user_id"`
		Ready        bool      `json:"ready"`
	}
	orderID, err := uuid.Parse(r.PathValue("id"))
	if err != nil || orderID == uuid.Nil || json.NewDecoder(r.Body).Decode(&input) != nil || input.AccountID == uuid.Nil ||
		input.MoodleUserID < 0 || (input.Ready && input.MoodleUserID == 0) {
		http.Error(w, "Invalid Moodle account request", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		http.Error(w, "Moodle account unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback(context.Background())

	var ciphertext, username, binding, email, name, surname string
	var moodleUserID int
	err = tx.QueryRow(ctx, `
		SELECT u.moodle_password_ciphertext, u.moodle_username, u.moodle_binding, COALESCE(NULLIF(u.moodle_email, ''), u.email), u.name, u.surname, u.moodle_user_id
		FROM management_users u
		JOIN management_orders o ON o.user_id = u.id
		WHERE o.id = $1 AND u.id = $2 AND o.status = 'SUCCESS'
		FOR UPDATE OF u
	`, orderID, input.AccountID).Scan(&ciphertext, &username, &binding, &email, &name, &surname, &moodleUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Paid order unavailable", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Moodle account unavailable", http.StatusServiceUnavailable)
		return
	}

	accountID := input.AccountID.String()
	if moodleUserID > 0 && username == "" {
		username = "psy-" + accountID
	}
	if input.MoodleUserID != 0 {
		if username == "" || ciphertext == "" || (moodleUserID != 0 && moodleUserID != input.MoodleUserID) {
			http.Error(w, "Moodle account binding conflict", http.StatusConflict)
			return
		}
		_, err = tx.Exec(ctx, `
			UPDATE management_users SET moodle_user_id = $2,
				moodle_username = CASE WHEN $4 THEN $3 ELSE moodle_username END,
				moodle_ready_at = CASE WHEN $4 THEN COALESCE(moodle_ready_at, now()) ELSE moodle_ready_at END
			WHERE id = $1
		`, input.AccountID, input.MoodleUserID, username, input.Ready)
		if err != nil || tx.Commit(ctx) != nil {
			http.Error(w, "Moodle account unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if moodleUserID != 0 {
		if tx.Commit(ctx) != nil {
			http.Error(w, "Moodle account unavailable", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"username": username, "moodle_user_id": moodleUserID, "email": email, "name": name,
		})
		return
	}

	var password string
	if username == "" || ciphertext == "" || binding == "" {
		username, password = newMoodleLogin()
		binding = "psy-" + strings.ToLower(rand.Text())
		ciphertext, err = app.MoodleCredentials.seal(accountID, password)
		if err == nil {
			_, err = tx.Exec(ctx, `
				UPDATE management_users SET moodle_username = $2, moodle_password_ciphertext = $3, moodle_binding = $4, moodle_email = $5
				WHERE id = $1`, input.AccountID, username, ciphertext, binding, email)
		}
	} else {
		password, err = app.MoodleCredentials.open(accountID, ciphertext)
	}
	if err != nil {
		http.Error(w, "Moodle account unavailable", http.StatusServiceUnavailable)
		return
	}
	var retired json.RawMessage
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(jsonb_agg(jsonb_build_object('binding', binding, 'username', username, 'moodle_user_id', moodle_user_id)), '[]'::jsonb)
		FROM management_retired_moodle_accounts WHERE email = $1 AND binding <> $2
	`, email, binding).Scan(&retired)
	if err != nil || tx.Commit(ctx) != nil {
		http.Error(w, "Moodle account unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username": username, "password": password, "name": name, "surname": surname, "email": email, "binding": binding, "retired": retired,
	})
}

func newMoodleLogin() (username, password string) {
	username = "psy-" + strings.ToLower(rand.Text()[:10])
	return username, newMoodlePassword()
}

func newMoodlePassword() string {
	return "P" + strings.ToLower(rand.Text()[:12]) + "7"
}

func (app *App) loadMoodleCredentials(ctx context.Context, session *Session) {
	var ciphertext, username, email string
	err := app.DB.QueryRow(ctx, `
		SELECT moodle_username, moodle_password_ciphertext, COALESCE(NULLIF(moodle_email, ''), email)
		FROM management_users WHERE id = $1 AND moodle_ready_at IS NOT NULL
	`, session.UserID).Scan(&username, &ciphertext, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil || app.MoodleCredentials == nil || username == "" {
		session.MoodleAccessUnavailable = true
		return
	}
	password, err := app.MoodleCredentials.open(session.UserID, ciphertext)
	if err == nil && strings.ContainsAny(password, "-_!@#$%^&*") {
		password, err = app.refreshMoodlePassword(ctx, session.UserID)
	}
	if err != nil {
		slog.Warn("load Moodle credentials", "error", err)
		session.MoodleAccessUnavailable = true
		return
	}
	session.MoodleUsername = email
	session.MoodlePassword = password
}

func (app *App) refreshMoodlePassword(ctx context.Context, accountID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := app.reserveMoodlePassword(ctx, accountID); err != nil {
		return "", err
	}
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(context.Background())
	var current, pending, binding, username string
	var moodleID int
	err = tx.QueryRow(ctx, `
		SELECT moodle_password_ciphertext, moodle_password_next_ciphertext, moodle_binding, moodle_username, moodle_user_id
		FROM management_users WHERE id = $1 AND moodle_ready_at IS NOT NULL FOR UPDATE
	`, accountID).Scan(&current, &pending, &binding, &username, &moodleID)
	if err != nil {
		return "", err
	}
	if pending == "" {
		return app.MoodleCredentials.open(accountID, current)
	}
	password, err := app.MoodleCredentials.open(accountID, pending)
	if err != nil {
		return "", err
	}
	if err := app.changeMoodlePassword(ctx, moodleID, binding, username, password); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_users SET moodle_password_ciphertext = $2, moodle_password_next_ciphertext = '' WHERE id = $1
	`, accountID, pending); err != nil {
		return "", err
	}
	return password, tx.Commit(ctx)
}

func (app *App) reserveMoodlePassword(ctx context.Context, accountID string) error {
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	var current, pending string
	err = tx.QueryRow(ctx, `
		SELECT moodle_password_ciphertext, moodle_password_next_ciphertext
		FROM management_users WHERE id = $1 AND moodle_ready_at IS NOT NULL FOR UPDATE
	`, accountID).Scan(&current, &pending)
	if err != nil {
		return err
	}
	password, err := app.MoodleCredentials.open(accountID, current)
	if err != nil {
		return err
	}
	if pending == "" && strings.ContainsAny(password, "-_!@#$%^&*") {
		ciphertext, err := app.MoodleCredentials.seal(accountID, newMoodlePassword())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE management_users SET moodle_password_next_ciphertext = $2 WHERE id = $1", accountID, ciphertext); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (app *App) changeMoodlePassword(ctx context.Context, userID int, binding, username, password string) error {
	if userID <= 0 || binding == "" || username == "" {
		return errors.New("Moodle account binding unavailable")
	}
	body, err := app.moodleAccountRequest(ctx, "core_user_get_users_by_field", url.Values{
		"field": {"idnumber"}, "values[0]": {binding},
	})
	if err != nil {
		return err
	}
	var users []struct {
		ID       int    `json:"id"`
		Username string `json:"username"`
		Binding  string `json:"idnumber"`
	}
	// The Moodle role can read the binding and user ID even when usernames are private.
	if json.Unmarshal(body, &users) != nil || len(users) != 1 || users[0].ID != userID || users[0].Binding != binding ||
		(users[0].Username != "" && users[0].Username != username) {
		return errors.New("Moodle account binding could not be verified")
	}
	body, err = app.moodleAccountRequest(ctx, "core_user_update_users", url.Values{
		"users[0][id]": {strconv.Itoa(userID)}, "users[0][password]": {password},
	})
	if err != nil {
		return err
	}
	var result struct {
		Warnings *[]json.RawMessage `json:"warnings"`
	}
	if json.Unmarshal(body, &result) != nil || result.Warnings == nil || len(*result.Warnings) != 0 {
		return errors.New("Moodle did not accept the new password")
	}
	return nil
}

func (app *App) moodleAccountRequest(ctx context.Context, function string, params url.Values) ([]byte, error) {
	if app.MoodleInternalURL == "" || app.MoodleToken == "" {
		return nil, errors.New("Moodle account service unavailable")
	}
	params.Set("wstoken", app.MoodleToken)
	params.Set("wsfunction", function)
	params.Set("moodlewsrestformat", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, app.MoodleInternalURL+"/webservice/rest/server.php", strings.NewReader(params.Encode()))
	if err != nil {
		return nil, errors.New("invalid Moodle account service configuration")
	}
	setMoodleForwardingHeaders(req, app.MoodleURL)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Moodle account request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Moodle account service returned HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, int64(api.MaxResponseBytes)))
}

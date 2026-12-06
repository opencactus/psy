package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

type registrationForm struct {
	Name         string
	Surname      string
	Email        string
	AgeConfirmed bool
}

func (app *App) registerPage(w http.ResponseWriter, r *http.Request) {
	app.renderRegistration(w, r, http.StatusOK, registrationForm{}, "")
}

func (app *App) renderRegistration(w http.ResponseWriter, r *http.Request, status int, form registrationForm, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := registrationPage(app.siteName(r.Context()), form, message).Render(r.Context(), w); err != nil {
		slog.Error("render registration page", "error", err)
	}
}

func (app *App) register(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		app.renderRegistration(w, r, http.StatusBadRequest, registrationForm{}, "Проверьте данные регистрации.")
		return
	}
	form := registrationForm{
		Name:         strings.TrimSpace(r.PostForm.Get("name")),
		Surname:      strings.TrimSpace(r.PostForm.Get("surname")),
		Email:        strings.TrimSpace(r.PostForm.Get("email")),
		AgeConfirmed: r.PostForm.Get("age_confirmed") == "yes",
	}
	if !form.AgeConfirmed {
		app.renderRegistration(w, r, http.StatusBadRequest, form, "Подтвердите, что вам исполнилось 18 лет.")
		return
	}
	email, err := normalizeEmail(form.Email)
	if err != nil {
		app.renderRegistration(w, r, http.StatusBadRequest, form, "Укажите корректный email.")
		return
	}
	password := r.PostForm.Get("password")
	if form.Name == "" || form.Surname == "" || len(form.Name) > 255 || len(form.Surname) > 255 {
		app.renderRegistration(w, r, http.StatusBadRequest, form, "Проверьте имя и фамилию.")
		return
	}
	if utf8.RuneCountInString(password) < 8 || len(password) > 72 {
		app.renderRegistration(w, r, http.StatusBadRequest, form, "Используйте пароль длиной от 8 символов и не более 72 байт.")
		return
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		app.renderRegistration(w, r, http.StatusServiceUnavailable, form, "Регистрация временно недоступна.")
		return
	}
	if app.InternalToken == "" {
		app.renderRegistration(w, r, http.StatusServiceUnavailable, form, "Подтверждение почты временно недоступно.")
		return
	}
	id := uuid.New()
	previous := registrationID(r)
	var saved uuid.UUID
	err = app.DB.QueryRow(r.Context(), `
		INSERT INTO management_registrations (id, email, name, surname, password_hash, expires_at, delivery_id)
		SELECT $1, $2, $3, $4, $5, now() + interval '20 minutes', $6
		WHERE NOT EXISTS (SELECT 1 FROM management_users WHERE email = $2)
		ON CONFLICT (email) DO UPDATE SET id = EXCLUDED.id, name = EXCLUDED.name, surname = EXCLUDED.surname,
			password_hash = EXCLUDED.password_hash, expires_at = EXCLUDED.expires_at, next_delivery_at = now(),
			resend_at = EXCLUDED.resend_at, failures = 0, sent_at = NULL, delivery_id = EXCLUDED.delivery_id
		WHERE management_registrations.expires_at <= now() OR
			(management_registrations.failures >= 6 AND management_registrations.resend_at <= now()) OR
			(management_registrations.id <> $7 AND management_registrations.resend_at <= now())
		RETURNING id
	`, id, email, form.Name, form.Surname, string(passwordHash), uuid.New(), previous).Scan(&saved)
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		err = app.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM management_users WHERE email = $1)`, email).Scan(&exists)
		if err == nil && exists {
			app.renderRegistration(w, r, http.StatusConflict, form, "Аккаунт с таким email уже существует. Войдите в личный кабинет.")
			return
		}
		if err == nil && previous != uuid.Nil {
			var same bool
			err = app.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM management_registrations WHERE id = $1 AND email = $2 AND expires_at > now())`, previous, email).Scan(&same)
			if err == nil && same {
				http.Redirect(w, r, "/office/register/verify", http.StatusSeeOther)
				return
			}
		}
		if err == nil {
			app.renderRegistration(w, r, http.StatusTooManyRequests, form, "Код уже запрошен. Попробуйте снова через минуту.")
			return
		}
	}
	if err != nil {
		slog.Error("store registration challenge", "error", err)
		app.renderRegistration(w, r, http.StatusServiceUnavailable, form, "Регистрация временно недоступна.")
		return
	}
	app.setRegistrationCookie(w, saved.String(), 20*60)
	http.Redirect(w, r, "/office/register/verify", http.StatusSeeOther)
}

const registrationCookie = "management_registration"

func registrationID(r *http.Request) uuid.UUID {
	cookie, err := r.Cookie(registrationCookie)
	if err != nil {
		return uuid.Nil
	}
	id, _ := uuid.Parse(cookie.Value)
	return id
}

func (app *App) setRegistrationCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: registrationCookie, Value: value, Path: "/office/register",
		HttpOnly: true, Secure: app.Secure, SameSite: http.SameSiteLaxMode, MaxAge: maxAge,
	})
}

func (app *App) registrationCode(id uuid.UUID) string {
	mac := hmac.New(sha256.New, []byte(app.InternalToken))
	mac.Write([]byte("psy registration email code\x00"))
	mac.Write(id[:])
	return fmt.Sprintf("%08d", binary.BigEndian.Uint64(mac.Sum(nil))%100000000)
}

func (app *App) registrationVerification(w http.ResponseWriter, r *http.Request) {
	app.showRegistrationVerification(w, r, http.StatusOK, "")
}

func (app *App) showRegistrationVerification(w http.ResponseWriter, r *http.Request, status int, message string) {
	var email string
	err := app.DB.QueryRow(r.Context(), `SELECT email FROM management_registrations WHERE id=$1 AND expires_at > now() AND failures < 6`, registrationID(r)).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		app.renderRegistration(w, r, http.StatusGone, registrationForm{}, "Код истёк или исчерпаны попытки ввода. Заполните форму ещё раз.")
		return
	}
	if err != nil {
		app.renderRegistration(w, r, http.StatusServiceUnavailable, registrationForm{}, "Подтверждение почты временно недоступно.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := registrationCodePage(app.siteName(r.Context()), email, message).Render(r.Context(), w); err != nil {
		slog.Error("render registration confirmation", "error", err)
	}
}

func (app *App) confirmRegistration(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if r.ParseForm() != nil {
		app.showRegistrationVerification(w, r, http.StatusBadRequest, "Введите восьмизначный код из письма.")
		return
	}
	ctx := r.Context()
	id := registrationID(r)
	unavailable := func() {
		app.showRegistrationVerification(w, r, http.StatusServiceUnavailable, "Подтверждение почты временно недоступно.")
	}
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		unavailable()
		return
	}
	defer tx.Rollback(ctx)
	var email, name, surname, passwordHash string
	err = tx.QueryRow(ctx, `
		SELECT email, name, surname, password_hash FROM management_registrations
		WHERE id = $1 AND expires_at > now() AND failures < 6 FOR UPDATE
	`, id).Scan(&email, &name, &surname, &passwordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		app.showRegistrationVerification(w, r, http.StatusGone, "")
		return
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		unavailable()
		return
	}
	code := strings.TrimSpace(r.PostForm.Get("code"))
	if !hmac.Equal([]byte(code), []byte(app.registrationCode(id))) {
		if _, err := tx.Exec(ctx, "UPDATE management_registrations SET failures = failures + 1 WHERE id = $1", id); err != nil || tx.Commit(ctx) != nil {
			_ = tx.Rollback(ctx)
			unavailable()
			return
		}
		app.showRegistrationVerification(w, r, http.StatusBadRequest, "Неверный код. Проверьте письмо и попробуйте ещё раз.")
		return
	}
	userID := uuid.NewString()
	inserted, err := tx.Exec(ctx, `
		INSERT INTO management_users (id, email, password_hash, role, name, surname, age_confirmed_at, email_confirmed_at)
		VALUES ($1, $2, $3, 'participant', $4, $5, now(), now())
		ON CONFLICT (email) DO NOTHING
	`, userID, email, passwordHash, name, surname)
	if err != nil {
		_ = tx.Rollback(ctx)
		unavailable()
		return
	}
	if inserted.RowsAffected() == 0 {
		_ = tx.Rollback(ctx)
		app.renderRegistration(w, r, http.StatusConflict, registrationForm{}, "Аккаунт с таким email уже существует. Войдите в личный кабинет.")
		return
	}
	token, err := app.createSession(ctx, tx, userID)
	if err != nil {
		_ = tx.Rollback(ctx)
		unavailable()
		return
	}
	if _, err := tx.Exec(ctx, "DELETE FROM management_registrations WHERE id = $1", id); err != nil || tx.Commit(ctx) != nil {
		_ = tx.Rollback(ctx)
		unavailable()
		return
	}
	app.setRegistrationCookie(w, "", -1)
	app.setSessionCookie(w, token)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (app *App) resendRegistration(w http.ResponseWriter, r *http.Request) {
	result, err := app.DB.Exec(r.Context(), `
		UPDATE management_registrations
		SET sent_at = NULL, delivery_id = $2, resend_at = now() + interval '1 minute', next_delivery_at = now()
		WHERE id = $1 AND resend_at <= now() AND expires_at > now() AND failures < 6 AND sent_at IS NOT NULL
	`, registrationID(r), uuid.New())
	if err != nil {
		app.showRegistrationVerification(w, r, http.StatusServiceUnavailable, "Не удалось запросить письмо. Попробуйте ещё раз позже.")
		return
	}
	if result.RowsAffected() == 0 {
		app.showRegistrationVerification(w, r, http.StatusTooManyRequests, "Письмо уже отправляется. Повторите запрос через минуту, если оно не пришло.")
		return
	}
	app.showRegistrationVerification(w, r, http.StatusOK, "Повторно отправляем письмо с кодом.")
}

func (app *App) claimRegistrationEmail(w http.ResponseWriter, r *http.Request) {
	var challengeID, deliveryID uuid.UUID
	var email, name string
	ctx := r.Context()
	err := app.DB.QueryRow(ctx, `
		UPDATE management_registrations SET next_delivery_at = now() + interval '45 seconds'
		WHERE id = (
			SELECT id FROM management_registrations
			WHERE expires_at > now() AND sent_at IS NULL AND next_delivery_at <= now() AND failures < 6
			ORDER BY next_delivery_at LIMIT 1 FOR UPDATE SKIP LOCKED
		) RETURNING id, delivery_id, email, name
	`).Scan(&challengeID, &deliveryID, &email, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		http.Error(w, "Registration queue unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"id": deliveryID.String(), "email": email, "name": name, "code": app.registrationCode(challengeID),
	})
}

func (app *App) finishRegistrationEmail(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid delivery ID", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	if _, err := app.DB.Exec(ctx, `UPDATE management_registrations SET sent_at = now() WHERE delivery_id = $1`, id); err != nil {
		http.Error(w, "Registration queue unavailable", http.StatusServiceUnavailable)
		return
	}
	// Remove expired unconfirmed signup details during normal queue traffic.
	_, _ = app.DB.Exec(ctx, `DELETE FROM management_registrations WHERE expires_at < $1`, time.Now().Add(-time.Hour))
	w.WriteHeader(http.StatusNoContent)
}

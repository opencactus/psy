package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

type staffProfile struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Surname     string      `json:"surname"`
	Email       string      `json:"email"`
	YandexEmail string      `json:"yandex_email"`
	GroupIDs    []uuid.UUID `json:"group_ids,omitempty"`
}

func (app *App) ensureStaffAccounts(ctx context.Context) error {
	for _, role := range []string{"owner", "methodist"} {
		email := strings.TrimSpace(os.Getenv("MANAGEMENT_" + strings.ToUpper(role) + "_EMAIL"))
		password := app.DemoPasswords[role]
		if app.DemoAuth && email == "" {
			email = role + "@example.com"
		}
		if email == "" {
			continue
		}
		valid, err := normalizeEmail(email)
		if err != nil || len(password) < 8 {
			return fmt.Errorf("invalid credentials for configured %s account", role)
		}
		if err := app.ensureStaffAccount(ctx, role, valid, password); err != nil {
			return fmt.Errorf("configure %s account: %w", role, err)
		}
	}
	return nil
}

func (app *App) ensureStaffAccount(ctx context.Context, role, email, password string) error {
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(73506)"); err != nil {
		return err
	}

	var currentID, currentEmail, configEmail, passwordHash string
	err = tx.QueryRow(ctx, `
		SELECT id::text, email, staff_config_email, password_hash
		FROM management_users WHERE role = $1 FOR UPDATE
	`, role).Scan(&currentID, &currentEmail, &configEmail, &passwordHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	// The methodist may have been assigned a different login in the office.
	// An explicit change to the configured email takes effect on startup.
	targetEmail := email
	if role == "methodist" && configEmail == email {
		targetEmail = currentEmail
	}
	targetID := currentID
	if targetEmail != currentEmail {
		var existingID, existingRole string
		err := tx.QueryRow(ctx, `SELECT id::text, role FROM management_users WHERE email = $1 FOR UPDATE`, targetEmail).Scan(&existingID, &existingRole)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if existingID != "" {
			if existingRole != "participant" {
				return errors.New("configured email belongs to another staff role")
			}
			if currentID != "" && role == "owner" {
				return errors.New("configured owner email is already in use")
			}
			if currentID != "" {
				// Keep any data attached to the former staff profile and remove its staff login.
				if _, err := tx.Exec(ctx, `
					UPDATE management_users SET role = 'participant', password_hash = '', staff_config_email = '' WHERE id = $1
				`, currentID); err != nil {
					return err
				}
			}
			targetID = existingID
			passwordHash = ""
		}
	}
	if targetID == "" || bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)) != nil {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		passwordHash = string(hash)
	} else if targetEmail == currentEmail && configEmail == email {
		return tx.Commit(ctx)
	}

	if targetID == "" {
		name := "Владелец"
		if role == "methodist" {
			name = "Методист"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO management_users (id, email, password_hash, role, name, staff_config_email)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, uuid.New(), targetEmail, passwordHash, role, name, email); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE management_users SET email = $2, password_hash = $3, role = $4, staff_config_email = $5, updated_at = now()
			WHERE id = $1
		`, targetID, targetEmail, passwordHash, role, email); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM management_sessions WHERE user_id = $1 OR user_id = NULLIF($2, '')::uuid`, targetID, currentID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

const teacherProfiles = `
	SELECT t.id::text, t.name, t.surname, t.email, t.yandex_email,
	       ARRAY(SELECT gt.group_id FROM management_group_teachers gt WHERE gt.teacher_id = t.id ORDER BY gt.group_id)
	FROM management_teachers t
`

func (app *App) ownerStaff(w http.ResponseWriter, r *http.Request, _ Session) {
	if r.URL.Path == "/api/v1/owner/teachers" {
		app.listStaff(w, r, teacherProfiles+` ORDER BY t.surname, t.name, t.id`)
		return
	}
	app.listStaff(w, r, `SELECT id::text, name, surname, email, yandex_email, ARRAY[]::uuid[] FROM management_users WHERE role = 'methodist'`)
}

func (app *App) groupTeachers(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	app.listStaff(w, r, teacherProfiles+`
		JOIN management_group_teachers gt ON gt.teacher_id = t.id
		WHERE gt.group_id = $1 ORDER BY t.surname, t.name, t.id`, id)
}

func (app *App) listStaff(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	rows, err := app.DB.Query(r.Context(), query, args...)
	if err != nil {
		http.Error(w, "Не удалось загрузить список.", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	result := []staffProfile{}
	for rows.Next() {
		var person staffProfile
		if err := rows.Scan(&person.ID, &person.Name, &person.Surname, &person.Email, &person.YandexEmail, &person.GroupIDs); err != nil {
			http.Error(w, "Не удалось загрузить список.", http.StatusServiceUnavailable)
			return
		}
		result = append(result, person)
	}
	if rows.Err() != nil {
		http.Error(w, "Не удалось загрузить список.", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) saveStaff(w http.ResponseWriter, r *http.Request, _ Session) {
	var person staffProfile
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if json.NewDecoder(r.Body).Decode(&person) != nil {
		http.Error(w, "Проверьте данные.", http.StatusBadRequest)
		return
	}
	person.Name, person.Surname = strings.TrimSpace(person.Name), strings.TrimSpace(person.Surname)
	email, err := normalizeEmail(person.Email)
	yandex, yandexErr := normalizeEmail(person.YandexEmail)
	if err != nil || yandexErr != nil || person.Name == "" || person.Surname == "" ||
		len(person.Name) > 255 || len(person.Surname) > 255 || len(email) > 254 || len(yandex) > 254 {
		http.Error(w, "Укажите имя, фамилию и два корректных email.", http.StatusBadRequest)
		return
	}
	person.Email, person.YandexEmail = email, yandex
	if r.Method == http.MethodPost || r.URL.Path == "/api/v1/owner/teachers/"+r.PathValue("id") {
		app.saveTeacher(w, r, person)
		return
	}

	ctx := r.Context()
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		staffWriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var oldEmail string
	err = tx.QueryRow(ctx, "SELECT email FROM management_users WHERE id = $1 AND role = 'methodist' FOR UPDATE", id).Scan(&oldEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE management_users SET name=$2, surname=$3, email=$4, yandex_email=$5, updated_at=now() WHERE id=$1`,
			id, person.Name, person.Surname, person.Email, person.YandexEmail)
	}
	if err == nil && oldEmail != person.Email {
		_, err = tx.Exec(ctx, "DELETE FROM management_sessions WHERE user_id = $1", id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		staffWriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) saveTeacher(w http.ResponseWriter, r *http.Request, person staffProfile) {
	create := r.Method == http.MethodPost
	id := uuid.New()
	if !create {
		var err error
		id, err = uuid.Parse(r.PathValue("id"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	ctx := r.Context()
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		staffWriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	query := `UPDATE management_teachers SET name=$2, surname=$3, email=$4, yandex_email=$5 WHERE id=$1`
	if create {
		query = `INSERT INTO management_teachers (id, name, surname, email, yandex_email)
			VALUES ($1, $2, $3, $4, $5)`
	}
	var staffEmail bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM management_users WHERE email=$1 AND role IN ('owner', 'methodist'))`, person.Email).Scan(&staffEmail)
	if err != nil {
		staffWriteError(w, err)
		return
	}
	if staffEmail {
		http.Error(w, "Этот email используется сотрудником.", http.StatusConflict)
		return
	}
	tag, err := tx.Exec(ctx, query, id, person.Name, person.Surname, person.Email, person.YandexEmail)
	if err != nil {
		staffWriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	if person.GroupIDs != nil {
		_, err = tx.Exec(ctx, `DELETE FROM management_group_teachers WHERE teacher_id = $1 AND group_id <> ALL($2::uuid[])`, id, person.GroupIDs)
		if err == nil {
			_, err = tx.Exec(ctx, `
				INSERT INTO management_group_teachers (teacher_id, group_id)
				SELECT $1, unnest($2::uuid[]) ON CONFLICT DO NOTHING
			`, id, person.GroupIDs)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		staffWriteError(w, err)
		return
	}
	if create {
		w.WriteHeader(http.StatusCreated)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func staffWriteError(w http.ResponseWriter, err error) {
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) {
		switch dbErr.Code {
		case "23505":
			http.Error(w, "Этот email уже используется.", http.StatusConflict)
			return
		case "23503":
			http.Error(w, "Одна из выбранных групп больше не существует.", http.StatusConflict)
			return
		}
	}
	http.Error(w, "Не удалось сохранить данные.", http.StatusServiceUnavailable)
}

func (app *App) deleteTeacher(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	result, err := app.DB.Exec(r.Context(), "DELETE FROM management_teachers WHERE id = $1", id)
	if err != nil {
		http.Error(w, "Не удалось удалить преподавателя.", http.StatusServiceUnavailable)
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

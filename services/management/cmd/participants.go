package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

type ownerParticipant struct {
	ID                string    `json:"id"`
	Email             string    `json:"email"`
	Name              string    `json:"name"`
	Surname           string    `json:"surname"`
	BusinessType      string    `json:"business_type"`
	ClassID           string    `json:"class_id"`
	ClassName         string    `json:"student_class"`
	ClassSymbol       string    `json:"class_symbol"`
	Note              string    `json:"note"`
	MarathonCompleted bool      `json:"marathon_completed"`
	CreatedAt         time.Time `json:"created_at"`
	GroupCount        int       `json:"group_count"`
	MoodleProfileURL  string    `json:"moodle_profile_url"`
}

func (app *App) ownerParticipants(w http.ResponseWriter, r *http.Request, _ Session) {
	rows, err := app.DB.Query(r.Context(), `
		SELECT u.id::text, u.email, u.name, u.surname, u.business_type,
		       COALESCE(c.id::text, ''), COALESCE(c.name, ''), COALESCE(c.symbol, ''), u.note, u.marathon_completed, u.created_at,
		       COALESCE(g.group_count, 0), u.moodle_user_id
		FROM management_users u
		LEFT JOIN management_classes c ON c.id = u.class_id
		LEFT JOIN (SELECT user_id, count(*) AS group_count FROM management_group_members GROUP BY user_id) g
		       ON g.user_id = u.id
		WHERE u.role = 'participant'
		ORDER BY u.surname, u.name, u.email`)
	if err != nil {
		http.Error(w, "Не удалось загрузить участников", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	participants := []ownerParticipant{}
	for rows.Next() {
		var participant ownerParticipant
		var moodleID int
		if err := rows.Scan(&participant.ID, &participant.Email, &participant.Name, &participant.Surname, &participant.BusinessType,
			&participant.ClassID, &participant.ClassName, &participant.ClassSymbol, &participant.Note, &participant.MarathonCompleted, &participant.CreatedAt,
			&participant.GroupCount, &moodleID); err != nil {
			http.Error(w, "Не удалось загрузить участников", http.StatusServiceUnavailable)
			return
		}
		if moodleID > 0 {
			participant.MoodleProfileURL = moodleRecordURL(app.MoodleURL, "/user/profile.php", moodleID)
		}
		participants = append(participants, participant)
	}
	if rows.Err() != nil {
		http.Error(w, "Не удалось загрузить участников", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, participants)
}

func (app *App) ownerParticipantGroups(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Некорректный участник", http.StatusBadRequest)
		return
	}
	rows, err := app.DB.Query(r.Context(), `
		SELECT g.id::text, COALESCE(f.number, 0), COALESCE(g.group_number, 0), g.name
		FROM management_group_members gm
		JOIN management_groups g ON g.id = gm.group_id
		LEFT JOIN management_flows f ON f.id = g.flow_id
		WHERE gm.user_id = $1
		ORDER BY f.number DESC NULLS LAST, g.group_number, g.name`, id)
	if err != nil {
		http.Error(w, "Не удалось загрузить группы участника", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	groups := []map[string]any{}
	for rows.Next() {
		var groupID, note string
		var flowNumber, groupNumber int
		if err := rows.Scan(&groupID, &flowNumber, &groupNumber, &note); err != nil {
			http.Error(w, "Не удалось загрузить группы участника", http.StatusServiceUnavailable)
			return
		}
		groups = append(groups, map[string]any{"id": groupID, "flow_number": flowNumber, "number": groupNumber, "note": note, "name": note, "special": flowNumber == 0})
	}
	if rows.Err() != nil {
		http.Error(w, "Не удалось загрузить группы участника", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, groups)
}

func (app *App) createOwnerParticipant(w http.ResponseWriter, r *http.Request, _ Session) {
	app.saveOwnerParticipant(w, r, uuid.New(), true)
}

func (app *App) updateOwnerParticipant(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Некорректный участник", http.StatusBadRequest)
		return
	}
	app.saveOwnerParticipant(w, r, id, false)
}

func (app *App) saveOwnerParticipant(w http.ResponseWriter, r *http.Request, id uuid.UUID, create bool) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	var groupIDs []uuid.UUID
	if value, provided := input["group_ids"]; provided {
		var err error
		groupIDs, err = uuidList(value)
		if err != nil {
			http.Error(w, "Некорректный список групп", http.StatusBadRequest)
			return
		}
	}
	var hash []byte
	if create {
		password := strings.TrimSpace(stringValue(input["password"]))
		if password == "" {
			password = randomSecret()
		}
		if len(password) > 72 {
			http.Error(w, "Слишком длинный пароль", http.StatusBadRequest)
			return
		}
		var err error
		hash, err = bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			participantSaveError(w, err)
			return
		}
	}

	ctx := r.Context()
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		participantSaveError(w, err)
		return
	}
	defer tx.Rollback(context.Background())
	participant := ownerParticipant{BusinessType: "client"}
	if !create {
		err := tx.QueryRow(ctx, `
			SELECT email, name, surname, business_type, COALESCE(class_id::text, ''), marathon_completed, note
			FROM management_users WHERE id = $1 AND role = 'participant' FOR UPDATE`, id).
			Scan(&participant.Email, &participant.Name, &participant.Surname, &participant.BusinessType,
				&participant.ClassID, &participant.MarathonCompleted, &participant.Note)
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			participantSaveError(w, err)
			return
		}
	}
	for field, destination := range map[string]*string{
		"email": &participant.Email, "name": &participant.Name, "surname": &participant.Surname,
		"business_type": &participant.BusinessType, "class_id": &participant.ClassID, "note": &participant.Note,
	} {
		if value, exists := input[field]; exists {
			*destination = strings.TrimSpace(stringValue(value))
		}
	}
	participant.Email, err = normalizeEmail(participant.Email)
	if err != nil {
		http.Error(w, "Укажите корректный email", http.StatusBadRequest)
		return
	}
	if participant.BusinessType != "client" && participant.BusinessType != "student" || len(participant.Name) > 255 || len(participant.Surname) > 255 {
		http.Error(w, "Проверьте имя, фамилию и бизнес-тип участника", http.StatusBadRequest)
		return
	}
	if participant.ClassID != "" {
		if _, err := uuid.Parse(participant.ClassID); err != nil {
			http.Error(w, "Выберите класс из списка", http.StatusBadRequest)
			return
		}
	}
	if value, exists := input["marathon_completed"]; exists {
		var valid bool
		participant.MarathonCompleted, valid = value.(bool)
		if !valid {
			http.Error(w, "Некорректный статус марафона", http.StatusBadRequest)
			return
		}
	}
	args := []any{id, participant.Email, participant.Name, participant.Surname, participant.BusinessType, participant.ClassID, participant.MarathonCompleted, participant.Note}
	status := http.StatusOK
	if create {
		_, err = tx.Exec(ctx, `
			INSERT INTO management_users (id, email, name, surname, business_type, class_id, marathon_completed, note, password_hash, role)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid, $7, $8, $9, 'participant')`, append(args, string(hash))...)
		status = http.StatusCreated
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE management_users SET email_confirmed_at = CASE WHEN email = $2 THEN email_confirmed_at END,
				email=$2, name=$3, surname=$4, business_type=$5,
				class_id=NULLIF($6, '')::uuid, marathon_completed=$7, note=$8, updated_at=now() WHERE id=$1`, args...)
	}
	if err != nil {
		participantSaveError(w, err)
		return
	}
	if err := addParticipantGroups(ctx, tx, id, groupIDs); err != nil {
		participantSaveError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		participantSaveError(w, err)
		return
	}
	writeJSON(w, status, map[string]string{"id": id.String()})
}

func participantSaveError(w http.ResponseWriter, err error) {
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) {
		switch dbErr.Code {
		case "23505":
			http.Error(w, "Этот email уже используется", http.StatusConflict)
			return
		case "23503":
			http.Error(w, "Выбранный класс или группа больше не существуют", http.StatusConflict)
			return
		}
	}
	slog.Warn("save participant", "error", err)
	http.Error(w, "Не удалось сохранить участника", http.StatusServiceUnavailable)
}

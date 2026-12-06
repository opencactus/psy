package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (app *App) assignGroupMember(w http.ResponseWriter, r *http.Request, _ Session) {
	groupID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	userID, err := uuid.Parse(stringValue(input["user_id"]))
	if err != nil {
		http.Error(w, "Invalid user ID", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		http.Error(w, "Не удалось назначить участника", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback(context.Background())
	var locked uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM management_users WHERE id=$1 AND role='participant' FOR UPDATE`, userID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Не удалось назначить участника", http.StatusServiceUnavailable)
		return
	}
	var regular, eligible, assigned, sameGroup bool
	err = tx.QueryRow(ctx, `
		SELECT g.flow_id IS NOT NULL,
		       `+chatEligibleOrder+`,
		       EXISTS (SELECT 1 FROM management_group_members gm JOIN management_groups other ON other.id = gm.group_id
		               WHERE gm.user_id = u.id AND (other.flow_id IS NULL) = (g.flow_id IS NULL)),
		       EXISTS (SELECT 1 FROM management_group_members gm WHERE gm.user_id = u.id AND gm.group_id = g.id)
		FROM management_groups g, management_users u
		WHERE g.id = $1 AND u.id = $2 AND u.role = 'participant'
	`, groupID, userID).Scan(&regular, &eligible, &assigned, &sameGroup)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Не удалось назначить участника", http.StatusServiceUnavailable)
		return
	}
	if queue := stringValue(input["queue"]); queue != "" {
		student, valid := studentQueue(queue)
		if !valid || student != regular {
			http.Error(w, "Выберите группу для этой очереди", http.StatusBadRequest)
			return
		}
		if !eligible || assigned && !sameGroup {
			http.Error(w, "Участник уже распределён или у него нет подходящей покупки", http.StatusConflict)
			return
		}
	}
	if err := addParticipantGroups(ctx, tx, userID, []uuid.UUID{groupID}); err != nil {
		http.Error(w, "Не удалось назначить участника", http.StatusServiceUnavailable)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Не удалось сохранить назначение", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"group_id": groupID.String(), "user_id": userID.String()})
}

func addParticipantGroups(ctx context.Context, tx sessionStore, userID uuid.UUID, groupIDs []uuid.UUID) error {
	if len(groupIDs) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO management_group_members (group_id, user_id, chat_notice_pending)
		SELECT target.id, u.id, `+chatEligibleOrder+`
		FROM unnest($2::uuid[]) AS target(id)
		JOIN management_users u ON u.id = $1 AND u.role = 'participant'
		LEFT JOIN management_groups g ON g.id = target.id
		ON CONFLICT DO NOTHING
	`, userID, groupIDs)
	return err
}

package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"psy/pkg/api"
)

const chatEligibleOrder = `EXISTS (
	SELECT 1
	FROM management_orders o
	JOIN management_services s ON s.id = o.service_id
	JOIN management_categories c ON c.id = s.category_id
	WHERE o.user_id = u.id AND ` + paidGroupOrder + `
	  AND c.makes_student = (g.flow_id IS NOT NULL)
)`

func chatLink(groupID, state string) string {
	if state == "ready" {
		return api.GroupChatPath(groupID)
	}
	return ""
}

func chatReturnPath(path string) string {
	raw, ok := strings.CutPrefix(path, "/office/groups/")
	if !ok {
		return ""
	}
	raw, ok = strings.CutSuffix(raw, "/chat")
	if id, err := uuid.Parse(raw); ok && err == nil && id.String() == raw {
		return path
	}
	return ""
}

func redirectToLogin(w http.ResponseWriter, r *http.Request, next, reason string) {
	params := url.Values{}
	if next = chatReturnPath(next); next != "" {
		params.Set("next", next)
	}
	if reason != "" {
		params.Set("error", reason)
	}
	location := "/office/login"
	if len(params) > 0 {
		location += "?" + params.Encode()
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}

func (app *App) joinGroupChat(w http.ResponseWriter, r *http.Request, session Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var hash, state string
	err = app.DB.QueryRow(r.Context(), `
		SELECT g.telemost_invite_hash, g.telemost_state
		FROM management_groups g
		WHERE g.id = $1 AND ($2 OR EXISTS (
			SELECT 1 FROM management_group_members gm WHERE gm.group_id = g.id AND gm.user_id = $3 AND $4 = ''
		) OR EXISTS (
			SELECT 1 FROM management_group_teachers gt WHERE gt.group_id = g.id AND gt.teacher_id = NULLIF($4, '')::uuid
		))`, id, hasRole(session.Role, "owner", "methodist"), session.UserID, session.TeacherID).Scan(&hash, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Чат временно недоступен", http.StatusServiceUnavailable)
		return
	}
	if state != "ready" || !api.ValidTransactionID(hash) {
		http.Error(w, "Приглашение в чат группы пока недоступно", http.StatusConflict)
		return
	}
	http.Redirect(w, r, "https://telemost.yandex.ru/join#"+hash, http.StatusSeeOther)
}

func (app *App) retryGroupChat(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	result, err := app.DB.Exec(r.Context(), `
		UPDATE management_groups SET telemost_state = CASE WHEN telemost_chat_id = '' THEN 'pending' ELSE 'link_pending' END,
			telemost_attempt = NULL, telemost_started_at = NULL
		WHERE id = $1 AND telemost_state IN ('', 'failed')`, id)
	if err != nil {
		http.Error(w, "Не удалось запланировать создание чата", http.StatusServiceUnavailable)
		return
	}
	if result.RowsAffected() == 0 {
		http.Error(w, "Состояние чата изменилось. Обновите список групп", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) internalOnly(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if app.InternalToken == "" ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+app.InternalToken)) != 1 {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		handler(w, r)
	}
}

func (app *App) claimTelemostChat(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Creating another chat after a lost response could duplicate it.
	// An existing chat can resume link setup using its current provider state.
	if _, err := app.DB.Exec(ctx, `
		UPDATE management_groups
		SET telemost_state = CASE WHEN telemost_state = 'creating' THEN 'uncertain' ELSE 'link_pending' END
		WHERE telemost_state IN ('creating', 'linking') AND telemost_started_at < now() - interval '2 minutes'`); err != nil {
		http.Error(w, "Chat queue unavailable", http.StatusServiceUnavailable)
		return
	}
	var job api.TelemostChatJob
	var groupNumber, flowNumber int
	var name string
	err := app.DB.QueryRow(ctx, `
		WITH job AS (
			SELECT g.id, COALESCE(f.number, 0) AS flow_number, COALESCE(g.group_number, 0) AS group_number, g.name
			FROM management_groups g LEFT JOIN management_flows f ON f.id = g.flow_id
			WHERE g.telemost_state IN ('pending', 'link_pending')
			ORDER BY g.created_at, g.id FOR UPDATE OF g SKIP LOCKED LIMIT 1
		)
		UPDATE management_groups g
		SET telemost_state = CASE WHEN g.telemost_state = 'pending' THEN 'creating' ELSE 'linking' END,
		    telemost_attempt = gen_random_uuid(), telemost_started_at = now()
		FROM job WHERE g.id = job.id
		RETURNING g.id::text, g.telemost_attempt::text, job.group_number, job.flow_number, job.name, g.telemost_chat_id
	`).Scan(&job.GroupID, &job.AttemptID, &groupNumber, &flowNumber, &name, &job.ChatID)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		http.Error(w, "Chat queue unavailable", http.StatusServiceUnavailable)
		return
	}
	job.GroupName = telemostGroupName(groupNumber, flowNumber, name)
	writeJSON(w, http.StatusOK, job)
}

func telemostGroupName(group, flow int, name string) string {
	if flow == 0 {
		return name
	}
	return fmt.Sprintf("%d Группа %d Поток", group, flow)
}

func (app *App) saveTelemostChat(w http.ResponseWriter, r *http.Request) {
	groupID, err := uuid.Parse(r.PathValue("id"))
	var result api.TelemostChatResult
	if err != nil || json.NewDecoder(r.Body).Decode(&result) != nil || !api.ValidTransactionID(result.AttemptID) {
		http.Error(w, "Invalid chat result", http.StatusBadRequest)
		return
	}

	next := result.Status
	switch result.Status {
	case "created":
		if result.ChatID == "" || len(result.ChatID) > 255 {
			http.Error(w, "Invalid chat identifier", http.StatusBadRequest)
			return
		}
		next = "link_pending"
		result.InviteHash = ""
	case "ready":
		if result.ChatID == "" || !api.ValidTransactionID(result.InviteHash) {
			http.Error(w, "Invalid chat invitation", http.StatusBadRequest)
			return
		}
	case "failed", "uncertain":
		result.ChatID, result.InviteHash = "", ""
	default:
		http.Error(w, "Invalid chat status", http.StatusBadRequest)
		return
	}

	updated, err := app.DB.Exec(r.Context(), `
		UPDATE management_groups
		SET telemost_state = $3,
		    telemost_chat_id = COALESCE(NULLIF($4, ''), telemost_chat_id),
		    telemost_invite_hash = COALESCE(NULLIF($5, ''), telemost_invite_hash)
		WHERE id = $1 AND telemost_attempt = $2::uuid AND (
		    telemost_state = $3
		    OR (telemost_state IN ('creating', 'uncertain') AND telemost_chat_id = '' AND $3 = 'link_pending')
		    OR (telemost_state IN ('linking', 'link_pending') AND telemost_chat_id = $4 AND $3 = 'ready')
		    OR (telemost_state IN ('creating', 'linking') AND $3 IN ('failed', 'uncertain'))
		)`, groupID, result.AttemptID, next, result.ChatID, result.InviteHash)
	if err != nil {
		http.Error(w, "Could not save chat result", http.StatusServiceUnavailable)
		return
	}
	if updated.RowsAffected() == 0 {
		http.Error(w, "Chat attempt is no longer current", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) nextChatInvite(w http.ResponseWriter, r *http.Request) {
	var event api.GroupChatInviteEvent
	var group, flow int
	var name string
	err := app.DB.QueryRow(r.Context(), `
		SELECT gm.group_id::text, gm.user_id::text, u.email, u.name, COALESCE(g.group_number, 0), COALESCE(f.number, 0), g.name
		FROM management_group_members gm
		JOIN management_users u ON u.id = gm.user_id AND u.role = 'participant'
		JOIN management_groups g ON g.id = gm.group_id AND g.telemost_state = 'ready'
		LEFT JOIN management_flows f ON f.id = g.flow_id
		WHERE gm.chat_notice_pending AND `+chatEligibleOrder+`
		ORDER BY gm.joined_at, gm.group_id, gm.user_id LIMIT 1
	`).Scan(&event.GroupID, &event.AccountID, &event.CustomerEmail, &event.CustomerName, &group, &flow, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		http.Error(w, "Invite queue unavailable", http.StatusServiceUnavailable)
		return
	}
	event.GroupName = telemostGroupName(group, flow, name)
	writeJSON(w, http.StatusOK, event)
}

func (app *App) finishChatInvite(w http.ResponseWriter, r *http.Request) {
	group, groupErr := uuid.Parse(r.PathValue("id"))
	account, accountErr := uuid.Parse(r.PathValue("account"))
	if groupErr != nil || accountErr != nil {
		http.Error(w, "Invalid group invitation", http.StatusBadRequest)
		return
	}
	if _, err := app.DB.Exec(r.Context(), `
		UPDATE management_group_members SET chat_notice_pending = false WHERE group_id = $1 AND user_id = $2
	`, group, account); err != nil {
		http.Error(w, "Could not confirm group invitation", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

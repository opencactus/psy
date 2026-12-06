package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"psy/pkg/api"
)

const calendarEligibleOrder = `EXISTS (
	SELECT 1
	FROM management_orders o
	JOIN management_services s ON s.id = o.service_id
	JOIN management_categories c ON c.id = s.category_id
	WHERE o.user_id = gm.user_id AND o.status = 'SUCCESS'
	  AND COALESCE(o.refund_status, '') NOT IN ('pending', 'succeeded')
	  AND c.requires_calendar
	  AND c.makes_student = (g.flow_id IS NOT NULL)
)`

type scheduleLink struct {
	Name string
	URL  string
}

func (app *App) loadScheduleLinks(ctx context.Context, session *Session) {
	query := `SELECT cr.name, cr.share_token::text
		FROM management_group_calendars cr
		JOIN management_groups g ON g.id = cr.group_id
		JOIN management_group_members gm ON gm.group_id = g.id
		WHERE cr.name <> '' AND gm.user_id = $1 AND ` + calendarEligibleOrder + `
		ORDER BY cr.name, cr.group_id`
	id := session.UserID
	if session.Role == "teacher" {
		query = `SELECT cr.name, cr.share_token::text
			FROM management_group_calendars cr
			JOIN management_group_teachers gt ON gt.group_id = cr.group_id
			WHERE cr.name <> '' AND gt.teacher_id = $1
			ORDER BY cr.name, cr.group_id`
		id = session.TeacherID
	}
	rows, err := app.DB.Query(ctx, query, id)
	if err != nil {
		slog.Error("load calendar links", "error", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var link scheduleLink
		var token string
		if err := rows.Scan(&link.Name, &token); err != nil {
			slog.Error("read calendar link", "error", err)
			return
		}
		link.URL = api.GroupSchedulePath(token)
		session.Calendars = append(session.Calendars, link)
	}
}

func (app *App) claimCalendarEmail(w http.ResponseWriter, r *http.Request) {
	var job api.GroupScheduleEmail
	ctx := r.Context()
	err := app.DB.QueryRow(ctx, `
		WITH candidate AS (
			SELECT gm.group_id, gm.user_id, u.email, u.name AS recipient, cr.name, cr.share_token
			FROM management_group_members gm
			JOIN management_users u ON u.id = gm.user_id AND u.role = 'participant'
			JOIN management_groups g ON g.id = gm.group_id
			JOIN management_group_calendars cr ON cr.group_id = g.id AND cr.name <> ''
			LEFT JOIN management_calendar_notices n ON n.group_id = gm.group_id AND n.user_id = gm.user_id
			WHERE n.sent_at IS NULL AND (n.next_delivery_at IS NULL OR n.next_delivery_at <= now())
			  AND `+calendarEligibleOrder+`
			ORDER BY n.next_delivery_at NULLS FIRST, gm.joined_at, gm.group_id, gm.user_id
			LIMIT 1
		), claimed AS (
			INSERT INTO management_calendar_notices (group_id, user_id, delivery_id, next_delivery_at)
			SELECT group_id, user_id, gen_random_uuid(), now() + interval '45 seconds' FROM candidate
			ON CONFLICT (group_id, user_id) DO UPDATE SET next_delivery_at = EXCLUDED.next_delivery_at
			WHERE management_calendar_notices.sent_at IS NULL AND management_calendar_notices.next_delivery_at <= now()
			RETURNING group_id, user_id, delivery_id
		)
		SELECT n.delivery_id::text, c.email, c.recipient, c.name, c.share_token::text
		FROM candidate c JOIN claimed n USING (group_id, user_id)
	`).Scan(&job.ID, &job.Email, &job.Name, &job.CalendarName, &job.Token)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		slog.Error("claim calendar email", "error", err)
		http.Error(w, "Calendar queue unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (app *App) finishCalendarEmail(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid delivery ID", http.StatusBadRequest)
		return
	}
	if _, err := app.DB.Exec(r.Context(), `UPDATE management_calendar_notices SET sent_at = COALESCE(sent_at, now()) WHERE delivery_id = $1`, id); err != nil {
		http.Error(w, "Calendar queue unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

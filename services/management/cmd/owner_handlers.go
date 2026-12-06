package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (app *App) ownerFlows(w http.ResponseWriter, r *http.Request, _ Session) {
	rows, err := app.DB.Query(r.Context(), `
		SELECT f.id::text, f.number,
		       COALESCE(f.name, ''),
		       f.created_at, f.completed_at,
		       count(DISTINCT g.id), count(DISTINCT gm.user_id)
		FROM management_flows f
		LEFT JOIN management_groups g ON g.flow_id = f.id
		LEFT JOIN management_group_members gm ON gm.group_id = g.id
		GROUP BY f.id, f.number, f.name, f.created_at, f.completed_at
		ORDER BY f.number DESC
	`)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, name string
		var number, groups, members int
		var createdAt time.Time
		var completedAt *time.Time
		if err := rows.Scan(&id, &number, &name, &createdAt, &completedAt, &groups, &members); err != nil {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{
			"id": id, "number": number, "name": name, "note": name,
			"created_at": createdAt, "completed_at": completedAt,
			"completed":   completedAt != nil,
			"group_count": groups, "member_count": members,
		})
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) createFlow(w http.ResponseWriter, r *http.Request, _ Session) {
	_, ok := decodeObject(w, r)
	if !ok {
		return
	}
	id := uuid.NewString()
	var number int
	if err := app.DB.QueryRow(r.Context(), `
		INSERT INTO management_flows (id, name) VALUES ($1, '')
		RETURNING number
	`, id).Scan(&number); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "number": number, "name": "", "note": ""})
}

func (app *App) updateFlow(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid flow ID", http.StatusBadRequest)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	var currentName string
	if err := app.DB.QueryRow(r.Context(), `SELECT name FROM management_flows WHERE id = $1`, id).Scan(&currentName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		}
		return
	}
	name := currentName
	if value, exists := input["note"]; exists {
		name = strings.TrimSpace(stringValue(value))
	} else if value, exists := input["name"]; exists {
		name = strings.TrimSpace(stringValue(value))
	}
	if len(name) > 255 {
		http.Error(w, "note is too long", http.StatusBadRequest)
		return
	}
	completed, completedProvided := input["completed"]
	completedValue := false
	if completedProvided {
		completedValue = boolValue(completed)
	}
	result, err := app.DB.Exec(r.Context(), `
		UPDATE management_flows
		SET name = $2,
		    completed_at = CASE
		        WHEN $3 THEN CASE WHEN $4 THEN COALESCE(completed_at, now()) ELSE NULL END
		        ELSE completed_at
		    END
		WHERE id = $1`, id, name, completedProvided, completedValue)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	var completedAt *time.Time
	if err := app.DB.QueryRow(r.Context(), `SELECT completed_at FROM management_flows WHERE id = $1`, id).Scan(&completedAt); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id.String(), "name": name, "note": name, "completed_at": completedAt, "completed": completedAt != nil})
}

func (app *App) ownerGroups(w http.ResponseWriter, r *http.Request, _ Session) {
	kind := r.URL.Query().Get("kind")
	if kind != "" && kind != "regular" && kind != "special" {
		http.Error(w, "Неизвестный тип группы", http.StatusBadRequest)
		return
	}
	rows, err := app.DB.Query(r.Context(), `
		SELECT g.id::text, COALESCE(g.flow_id::text, ''), COALESCE(f.number, 0), COALESCE(g.group_number, 0),
		       COALESCE(g.name, ''), g.telemost_state, COALESCE(gc.name, ''),
               (SELECT count(*) FROM management_group_teachers gt WHERE gt.group_id = g.id),
		       count(DISTINCT gm.user_id),
		       COALESCE((
				SELECT jsonb_agg(jsonb_build_object('name', cstats.class_name, 'symbol', cstats.symbol, 'count', cstats.member_count)
					ORDER BY cstats.member_count DESC, cstats.class_name)
				FROM (
					SELECT COALESCE(c.name, 'Без класса') AS class_name,
					       COALESCE(c.symbol, '') AS symbol,
					       count(DISTINCT gm2.user_id) AS member_count
					FROM management_group_members gm2
					JOIN management_users u ON u.id = gm2.user_id
					LEFT JOIN management_classes c ON c.id = u.class_id
					WHERE gm2.group_id = g.id
					GROUP BY COALESCE(c.name, 'Без класса'), COALESCE(c.symbol, '')
				) cstats
			), '[]'::jsonb)
		FROM management_groups g
		LEFT JOIN management_flows f ON f.id = g.flow_id
		LEFT JOIN management_group_calendars gc ON gc.group_id = g.id
		LEFT JOIN management_group_members gm ON gm.group_id = g.id
		WHERE $1 = '' OR ($1 = 'special') = (g.flow_id IS NULL)
		GROUP BY g.id, g.flow_id, f.number, g.group_number, g.name, g.telemost_state, gc.name
		ORDER BY f.number DESC NULLS LAST, g.group_number ASC, g.name, g.id
	`, kind)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, flowID, name, chatState, calendarName string
		var flowNumber, number, memberCount, teacherCount int
		var classCounts []byte
		if err := rows.Scan(&id, &flowID, &flowNumber, &number, &name, &chatState, &calendarName, &teacherCount, &memberCount, &classCounts); err != nil {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
			return
		}
		var classes []map[string]any
		if err := json.Unmarshal(classCounts, &classes); err != nil {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{
			"id": id, "flow_id": flowID, "flow_number": flowNumber,
			"number": number, "name": name, "note": name, "special": flowID == "",
			"chat_url": chatLink(id, chatState), "chat_state": chatState, "calendar_name": calendarName,
			"member_count": memberCount, "teacher_count": teacherCount, "class_counts": classes,
		})
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) ownerGroupMembers(w http.ResponseWriter, r *http.Request, _ Session) {
	groupID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}
	rows, err := app.DB.Query(r.Context(), `
		SELECT u.id::text, u.email, u.name, u.surname, COALESCE(c.name, ''), COALESCE(c.symbol, ''), u.marathon_completed
		FROM management_group_members gm
		JOIN management_users u ON u.id = gm.user_id
		LEFT JOIN management_classes c ON c.id = u.class_id
		WHERE gm.group_id = $1
		ORDER BY u.surname, u.name, u.email`, groupID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, email, name, surname, studentClass, classSymbol string
		var marathonCompleted bool
		if err := rows.Scan(&id, &email, &name, &surname, &studentClass, &classSymbol, &marathonCompleted); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{"id": id, "email": email, "name": name, "surname": surname, "student_class": studentClass, "class_symbol": classSymbol, "marathon_completed": marathonCompleted})
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) ownerParticipantPurchases(w http.ResponseWriter, r *http.Request, _ Session) {
	userID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid participant ID", http.StatusBadRequest)
		return
	}
	rows, err := app.DB.Query(r.Context(), `
		SELECT id::text, service_title, service_price, status, refund_status, created_at
		FROM management_orders
		WHERE user_id = $1
		ORDER BY created_at DESC
		LIMIT 100`, userID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, title, status, refundStatus string
		var price int
		var createdAt time.Time
		if err := rows.Scan(&id, &title, &price, &status, &refundStatus, &createdAt); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{
			"id": id, "service_title": title, "service_price": price,
			"status": status, "refund_status": refundStatus, "created_at": createdAt,
		})
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) deleteOwnerParticipant(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid participant ID", http.StatusBadRequest)
		return
	}
	tx, err := app.DB.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(r.Context(), `
		INSERT INTO management_retired_moodle_accounts (binding, email, username, moodle_user_id)
		SELECT moodle_binding, COALESCE(NULLIF(moodle_email, ''), email), moodle_username, moodle_user_id
		FROM management_users WHERE id=$1 AND role='participant' AND moodle_binding<>'' AND moodle_username<>''
		FOR UPDATE
		ON CONFLICT (binding) DO UPDATE SET moodle_user_id=EXCLUDED.moodle_user_id
	`, id); err != nil {
		http.Error(w, "Не удалось сохранить привязку удаляемого аккаунта Moodle", http.StatusServiceUnavailable)
		return
	}
	if _, err = tx.Exec(r.Context(), `UPDATE management_orders SET user_id = NULL, updated_at = now() WHERE user_id = $1`, id); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "participant could not be deleted"})
		return
	}
	result, err := tx.Exec(r.Context(), `DELETE FROM management_users WHERE id = $1 AND role = 'participant'`, id)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "participant could not be deleted"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "participant could not be deleted"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ownerRefundOrder asks the payment service to perform a provider refund and
// records the request state in the management database so the owner sees the
// result immediately in the cabinet. The payment service remains the source
// of truth for the provider transaction and will update its own state as the
// provider confirms the refund.
func (app *App) ownerRefundOrder(w http.ResponseWriter, r *http.Request, _ Session) {
	orderID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid order ID", http.StatusBadRequest)
		return
	}
	var status, refundStatus string
	if err := app.DB.QueryRow(r.Context(), `
		SELECT status, refund_status
		FROM management_orders
		WHERE id = $1`, orderID).Scan(&status, &refundStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		}
		return
	}
	if refundStatus == "succeeded" {
		writeJSON(w, http.StatusOK, map[string]string{"status": refundStatus})
		return
	}
	if refundStatus == "pending" {
		writeJSON(w, http.StatusOK, map[string]string{"status": refundStatus})
		return
	}
	if strings.ToUpper(status) != "SUCCESS" {
		http.Error(w, "Order is not refundable", http.StatusConflict)
		return
	}
	if app.PaymentURL == "" {
		http.Error(w, "Payment service is not configured", http.StatusServiceUnavailable)
		return
	}
	endpoint := strings.TrimRight(app.PaymentURL, "/") + "/internal/orders/" + orderID.String() + "/refund"
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, nil)
	if err != nil {
		http.Error(w, "Refund unavailable", http.StatusServiceUnavailable)
		return
	}
	request.Header.Set("Authorization", "Bearer "+app.PaymentToken)
	response, err := (&http.Client{Timeout: 20 * time.Second}).Do(request)
	if err != nil {
		_, _ = app.DB.Exec(r.Context(), `UPDATE management_orders SET refund_status = 'failed', updated_at = now() WHERE id = $1`, orderID)
		http.Error(w, "Возврат пока не выполнен", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
		_, _ = app.DB.Exec(r.Context(), `UPDATE management_orders SET refund_status = 'failed', updated_at = now() WHERE id = $1`, orderID)
		http.Error(w, "Возврат пока не выполнен", http.StatusBadGateway)
		return
	}
	var refundResponse struct {
		Status string `json:"status"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 4<<10)).Decode(&refundResponse)
	refundStatus = strings.ToLower(strings.TrimSpace(refundResponse.Status))
	if refundStatus == "" {
		refundStatus = "pending"
	}
	if _, err := app.DB.Exec(r.Context(), `UPDATE management_orders SET refund_status = $2, updated_at = now() WHERE id = $1`, orderID, refundStatus); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": refundStatus})
}

func (app *App) createSpecialGroup(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	if name == "" || len(name) > 255 {
		http.Error(w, "Укажите название специальной группы", http.StatusBadRequest)
		return
	}
	id := uuid.NewString()
	if _, err := app.DB.Exec(r.Context(), `
		INSERT INTO management_groups (id, flow_id, group_number, name, telemost_state)
		VALUES ($1, NULL, NULL, $2, 'pending')`, id, name); err != nil {
		http.Error(w, "Не удалось создать специальную группу", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": name, "special": true, "chat_state": "pending"})
}

func (app *App) createGroup(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	flowID, err := uuid.Parse(stringValue(input["flow_id"]))
	if err != nil {
		http.Error(w, "valid flow_id is required", 400)
		return
	}
	id := uuid.NewString()
	tx, err := app.DB.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer tx.Rollback(context.Background())
	var flowNumber int
	if err := tx.QueryRow(r.Context(), `SELECT number FROM management_flows WHERE id = $1 FOR UPDATE`, flowID).Scan(&flowNumber); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "flow not found", http.StatusBadRequest)
		} else {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		}
		return
	}
	name := strings.TrimSpace(stringValue(input["note"]))
	if name == "" {
		name = strings.TrimSpace(stringValue(input["name"]))
	}
	if len(name) > 255 {
		http.Error(w, "note is too long", http.StatusBadRequest)
		return
	}
	var number int
	err = tx.QueryRow(r.Context(), `
		INSERT INTO management_groups (id, flow_id, group_number, name, telemost_state)
		VALUES ($1, $2, COALESCE((SELECT max(group_number) + 1 FROM management_groups WHERE flow_id = $2), 1), $3, 'pending')
		RETURNING group_number
	`, id, flowID, name).Scan(&number)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "flow_id": flowID.String(), "flow_number": flowNumber, "number": number, "name": name, "note": name})
}

func (app *App) updateGroup(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	var name string
	var special bool
	if err := app.DB.QueryRow(r.Context(), `SELECT name, flow_id IS NULL FROM management_groups WHERE id = $1`, id).Scan(&name, &special); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		}
		return
	}
	if value, exists := input["note"]; exists {
		name = strings.TrimSpace(stringValue(value))
	} else if value, exists := input["name"]; exists {
		name = strings.TrimSpace(stringValue(value))
	}
	if len(name) > 255 || special && name == "" {
		http.Error(w, "Проверьте название или заметку группы", http.StatusBadRequest)
		return
	}
	result, err := app.DB.Exec(r.Context(), `
		UPDATE management_groups
		SET name = $2
		WHERE id = $1`, id, name)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id.String()})
}

func (app *App) ownerCategories(w http.ResponseWriter, r *http.Request, _ Session) {
	rows, err := app.DB.Query(r.Context(), `SELECT id::text, name, makes_student, requires_group, allow_repeat_purchase, requires_calendar FROM management_categories ORDER BY sort_order, name, id`)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, name string
		var student, group, repeat, calendar bool
		if err := rows.Scan(&id, &name, &student, &group, &repeat, &calendar); err != nil {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{"id": id, "name": name, "makes_student": student, "requires_group": group, "allow_repeat_purchase": repeat, "requires_calendar": calendar})
	}
	if rows.Err() != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) createCategory(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	if name == "" || len(name) > 255 {
		http.Error(w, "name is required", 400)
		return
	}
	repeat := true
	if value, provided := input["allow_repeat_purchase"]; provided {
		repeat = boolValue(value)
	}
	id := uuid.NewString()
	tx, err := app.DB.Begin(r.Context())
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(r.Context(), `LOCK TABLE management_categories IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	_, err = tx.Exec(r.Context(), `
		INSERT INTO management_categories (id, name, makes_student, requires_group, allow_repeat_purchase, requires_calendar, sort_order)
		SELECT $1, $2, $3, $4, $5, $6, COALESCE(MAX(sort_order) + 1, 0) FROM management_categories`,
		id, name, boolValue(input["makes_student"]), boolValue(input["requires_group"]), repeat, boolValue(input["requires_calendar"]))
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "category already exists"})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (app *App) updateCategory(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid category ID", 400)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	if name == "" || len(name) > 255 {
		http.Error(w, "name is required", 400)
		return
	}
	var repeat *bool
	if value, provided := input["allow_repeat_purchase"]; provided {
		allow := boolValue(value)
		repeat = &allow
	}
	var calendar *bool
	if value, provided := input["requires_calendar"]; provided {
		required := boolValue(value)
		calendar = &required
	}
	result, err := app.DB.Exec(r.Context(), `UPDATE management_categories SET name=$2, makes_student=$3, requires_group=$4, allow_repeat_purchase=COALESCE($5::boolean, allow_repeat_purchase), requires_calendar=COALESCE($6::boolean, requires_calendar) WHERE id=$1`, id, name, boolValue(input["makes_student"]), boolValue(input["requires_group"]), repeat, calendar)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": "category could not be updated"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id.String()})
}

// deleteCategory removes a category when it is no longer referenced by a
// service. Categories are used as part of the service catalog, so deleting a
// referenced category would either fail with an opaque foreign-key error or
// leave the owner with a broken catalog. Return an actionable conflict instead.
func (app *App) deleteCategory(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Некорректный идентификатор категории", http.StatusBadRequest)
		return
	}

	var serviceCount int
	if err := app.DB.QueryRow(r.Context(), `SELECT COUNT(*) FROM management_services WHERE category_id = $1`, id).Scan(&serviceCount); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error":   "category deletion unavailable",
			"message": "Не удалось проверить связи категории с услугами",
		})
		return
	}
	if serviceCount > 0 {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":   "category is used by services",
			"message": "Категория используется услугами. Сначала измените категорию у этих услуг.",
		})
		return
	}

	result, err := app.DB.Exec(r.Context(), `DELETE FROM management_categories WHERE id = $1`, id)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error":   "category deletion unavailable",
			"message": "Не удалось удалить категорию",
		})
		return
	}
	if result.RowsAffected() == 0 {
		http.Error(w, "Категория не найдена", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) ownerClasses(w http.ResponseWriter, r *http.Request, _ Session) {
	rows, err := app.DB.Query(r.Context(), `SELECT id::text, name, symbol FROM management_classes ORDER BY name`)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, name, symbol string
		if err := rows.Scan(&id, &name, &symbol); err != nil {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{"id": id, "name": name, "symbol": symbol})
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) createClass(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	if name == "" || len(name) > 255 {
		http.Error(w, "name is required", 400)
		return
	}
	id := uuid.NewString()
	_, err := app.DB.Exec(r.Context(), `INSERT INTO management_classes (id, name, symbol) VALUES ($1, $2, $3)`, id, name, stringValue(input["symbol"]))
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "class already exists"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (app *App) updateClass(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid class ID", 400)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	if name == "" || len(name) > 255 {
		http.Error(w, "name is required", 400)
		return
	}
	result, err := app.DB.Exec(r.Context(), `UPDATE management_classes SET name=$2, symbol=$3 WHERE id=$1`, id, name, stringValue(input["symbol"]))
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": "class could not be updated"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id.String()})
}

func (app *App) ownerServices(w http.ResponseWriter, r *http.Request, _ Session) {
	rows, err := app.DB.Query(r.Context(), `
		SELECT s.id::text, s.legacy_id, s.title, s.short_desc, s.full_desc, s.image, s.price, s.old_price, s.sort_order,
		       COALESCE(s.category_id::text, ''), COALESCE(c.name, ''), COALESCE(s.class_id::text, ''), s.archived_at IS NOT NULL
		FROM management_services s
		LEFT JOIN management_categories c ON c.id = s.category_id
		ORDER BY s.sort_order, s.created_at, s.legacy_id
	`)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, title, shortDesc, fullDesc, image, categoryID, categoryName, classID string
		var legacyID, price, oldPrice, sortOrder int
		var archived bool
		if err := rows.Scan(&id, &legacyID, &title, &shortDesc, &fullDesc, &image, &price, &oldPrice, &sortOrder, &categoryID, &categoryName, &classID, &archived); err != nil {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{"id": id, "legacy_id": legacyID, "title": title, "short_desc": shortDesc, "full_desc": fullDesc, "image": image, "price": price, "old_price": oldPrice, "sort_order": sortOrder, "category_id": categoryID, "category_name": categoryName, "class_id": classID, "archived": archived})
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) archiveService(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid service ID", http.StatusBadRequest)
		return
	}
	result, err := app.DB.Exec(r.Context(), `UPDATE management_services SET archived_at = COALESCE(archived_at, now()), updated_at = now() WHERE id = $1`, id)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) restoreService(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid service ID", http.StatusBadRequest)
		return
	}
	result, err := app.DB.Exec(r.Context(), `UPDATE management_services SET archived_at = NULL, updated_at = now() WHERE id = $1`, id)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeObject(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	var input map[string]any
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return nil, false
	}
	return input, true
}

func stringValue(value any) string {
	if value, ok := value.(string); ok {
		return value
	}
	return ""
}

func boolValue(value any) bool {
	b, ok := value.(bool)
	return ok && b
}

func intValue(value any) int {
	switch value := value.(type) {
	case float64:
		return int(value)
	case json.Number:
		n, _ := value.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(value))
		return n
	}
	return 0
}

func nullableUUID(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	id, err := uuid.Parse(value)
	if err != nil {
		return nil
	}
	return id
}

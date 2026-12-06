package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var homepageFields = []string{"page_title", "hero_title", "hero_subtitle", "hero_button", "footer_title", "footer_desc", "contact_phone", "contact_email"}

func (app *App) ownerHomepage(w http.ResponseWriter, r *http.Request, _ Session) {
	var page catalogHomepageDTO
	err := app.DB.QueryRow(r.Context(), `SELECT page_title, hero_title, hero_subtitle, hero_button, footer_title, footer_desc, contact_phone, contact_email FROM management_homepage WHERE id = true`).Scan(
		&page.PageTitle, &page.HeroTitle, &page.HeroSubtitle, &page.HeroButton, &page.FooterTitle, &page.FooterDesc, &page.ContactPhone, &page.ContactEmail)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (app *App) updateHomepage(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	values := make([]string, len(homepageFields))
	for i, field := range homepageFields {
		value, exists := input[field]
		if !exists {
			http.Error(w, "all homepage fields are required", http.StatusBadRequest)
			return
		}
		values[i] = strings.TrimSpace(stringValue(value))
		if len(values[i]) > 10000 {
			http.Error(w, "homepage field is too long", http.StatusBadRequest)
			return
		}
	}
	_, err := app.DB.Exec(r.Context(), `
		UPDATE management_homepage
		SET page_title=$1, hero_title=$2, hero_subtitle=$3, hero_button=$4,
		    footer_title=$5, footer_desc=$6, contact_phone=$7, contact_email=$8
		WHERE id = true`, values[0], values[1], values[2], values[3], values[4], values[5], values[6], values[7])
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	app.ownerHomepage(w, r, Session{})
}

func (app *App) ownerReviews(w http.ResponseWriter, r *http.Request, _ Session) {
	rows, err := app.DB.Query(r.Context(), `SELECT id::text, legacy_id, author, body, source_url, visible FROM management_reviews ORDER BY created_at, legacy_id`)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, author, body, source string
		var legacyID int
		var visible bool
		if err := rows.Scan(&id, &legacyID, &author, &body, &source, &visible); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{"id": id, "legacy_id": legacyID, "author": author, "body": body, "text": body, "source_url": source, "link": source, "visible": visible})
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) createReview(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	author := strings.TrimSpace(stringValue(input["author"]))
	body := strings.TrimSpace(stringValue(input["body"]))
	if author == "" || body == "" || len(author) > 255 || len(body) > 10000 {
		http.Error(w, "author and body are required", http.StatusBadRequest)
		return
	}
	id := uuid.NewString()
	_, err := app.DB.Exec(r.Context(), `INSERT INTO management_reviews (id, author, body, source_url, visible) VALUES ($1, $2, $3, $4, $5)`, id, author, body, stringValue(input["source_url"]), boolValue(input["visible"]))
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "review could not be created"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (app *App) updateReview(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid review ID", http.StatusBadRequest)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	var author, body, source string
	var visible bool
	if err := app.DB.QueryRow(r.Context(), `SELECT author, body, source_url, visible FROM management_reviews WHERE id = $1`, id).Scan(&author, &body, &source, &visible); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		}
		return
	}
	if value, exists := input["author"]; exists {
		author = strings.TrimSpace(stringValue(value))
	}
	if value, exists := input["body"]; exists {
		body = strings.TrimSpace(stringValue(value))
	}
	if value, exists := input["source_url"]; exists {
		source = stringValue(value)
	}
	if value, exists := input["visible"]; exists {
		visible = boolValue(value)
	}
	if author == "" || body == "" || len(author) > 255 || len(body) > 10000 {
		http.Error(w, "author and body are required", 400)
		return
	}
	_, err = app.DB.Exec(r.Context(), `UPDATE management_reviews SET author=$2, body=$3, source_url=$4, visible=$5 WHERE id=$1`, id, author, body, source, visible)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id.String()})
}

func (app *App) deleteReview(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid review ID", 400)
		return
	}
	tx, err := app.DB.Begin(r.Context())
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(r.Context(), `DELETE FROM management_service_reviews WHERE review_id=$1`, id); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	result, err := tx.Exec(r.Context(), `DELETE FROM management_reviews WHERE id=$1`, id)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) ownerCourses(w http.ResponseWriter, r *http.Request, _ Session) {
	// Moodle is the source of truth for the list of courses. A temporary
	// Moodle outage must not hide courses already imported into management,
	// so keep serving the local snapshot when synchronization fails.
	syncErr := error(nil)
	if _, err := app.syncMoodleCourses(r.Context()); err != nil {
		// A stale local snapshot is preferable to hiding all courses during a
		// temporary Moodle outage. The explicit sync endpoint reports failures.
		slog.Warn("Moodle course sync failed; serving local snapshot", "error", err)
		syncErr = err
	}
	rows, err := app.DB.Query(r.Context(), `SELECT id::text, legacy_id, name, moodle_course_id FROM management_courses WHERE moodle_course_id > 1 ORDER BY name`)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, name string
		var legacyID, moodleID int
		if err := rows.Scan(&id, &legacyID, &name, &moodleID); err != nil {
			writeJSON(w, 503, map[string]string{"error": "database unavailable"})
			return
		}
		result = append(result, map[string]any{
			"id": id, "legacy_id": legacyID, "name": name, "moodle_course_id": moodleID,
			"url": moodleCourseURL(app.MoodleURL, moodleID),
		})
	}
	if syncErr != nil && len(result) == 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error":   "moodle_sync_failed",
			"message": syncErr.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) syncOwnerCourses(w http.ResponseWriter, r *http.Request, _ Session) {
	count, err := app.syncMoodleCourses(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error":   "moodle_sync_failed",
			"message": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"synced": count})
}

func (app *App) createCourse(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	moodleID := intValue(input["moodle_course_id"])
	if name == "" || moodleID <= 0 {
		http.Error(w, "name and moodle_course_id are required", 400)
		return
	}
	id := uuid.NewString()
	if _, err := app.DB.Exec(r.Context(), `INSERT INTO management_courses (id, name, moodle_course_id) VALUES ($1,$2,$3)`, id, name, moodleID); err != nil {
		writeJSON(w, 409, map[string]string{"error": "course could not be created"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (app *App) updateCourse(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid course ID", 400)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	if name == "" {
		http.Error(w, "name is required", 400)
		return
	}
	var moodleID int
	if err := app.DB.QueryRow(r.Context(), `SELECT moodle_course_id FROM management_courses WHERE id=$1`, id).Scan(&moodleID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		}
		return
	}
	if value, exists := input["moodle_course_id"]; exists {
		moodleID = intValue(value)
	}
	if moodleID <= 0 {
		http.Error(w, "moodle_course_id must be positive", 400)
		return
	}
	result, err := app.DB.Exec(r.Context(), `UPDATE management_courses SET name=$2, moodle_course_id=$3 WHERE id=$1`, id, name, moodleID)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": "course could not be updated"})
		return
	}
	if result.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id.String()})
}

// moodleCourseURL returns a link to the public Moodle course page. The base
// URL is configured by the deployment, while the course ID is encoded as a
// query parameter instead of concatenated into HTML or JavaScript.
func moodleCourseURL(baseURL string, courseID int) string {
	if courseID <= 1 {
		return ""
	}
	return moodleRecordURL(baseURL, "/course/view.php", courseID)
}

func moodleRecordURL(baseURL, path string, id int) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + path
	query := parsed.Query()
	query.Set("id", strconv.Itoa(id))
	parsed.RawQuery = query.Encode()
	parsed.Fragment = ""
	return parsed.String()
}

func (app *App) reorderServices(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	categoryID := stringValue(input["category_id"])
	if categoryID != "" {
		if _, err := uuid.Parse(categoryID); err != nil {
			http.Error(w, "Некорректная категория", http.StatusBadRequest)
			return
		}
	}
	app.saveCatalogOrder(w, r, input["ids"], &categoryID)
}

func (app *App) reorderCategories(w http.ResponseWriter, r *http.Request, _ Session) {
	input, ok := decodeObject(w, r)
	if ok {
		app.saveCatalogOrder(w, r, input["ids"], nil)
	}
}

func (app *App) saveCatalogOrder(w http.ResponseWriter, r *http.Request, value any, categoryID *string) {
	ids, err := uuidList(value)
	if err != nil {
		http.Error(w, "ids must be an array of UUIDs", 400)
		return
	}
	ctx := r.Context()
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer tx.Rollback(context.Background())
	table := "management_categories"
	filter := ""
	countArgs := []any{}
	updateArgs := []any{ids}
	if categoryID != nil {
		table = "management_services"
		filter = "archived_at IS NULL AND category_id IS NOT DISTINCT FROM NULLIF(%s, '')::uuid"
		countArgs = append(countArgs, *categoryID)
		updateArgs = append(updateArgs, *categoryID)
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	countSQL := "SELECT count(*) FROM " + table
	updateSQL := "UPDATE " + table + " SET sort_order = ordered.position - 1" +
		" FROM unnest($1::uuid[]) WITH ORDINALITY AS ordered(id, position) WHERE " + table + ".id = ordered.id"
	if filter != "" {
		countSQL += " WHERE " + fmt.Sprintf(filter, "$1")
		updateSQL += " AND " + fmt.Sprintf(filter, "$2")
	}
	var count int
	if err := tx.QueryRow(ctx, countSQL, countArgs...).Scan(&count); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	conflict := map[string]string{"message": "Список изменился. Обновите данные и повторите перестановку."}
	if count != len(ids) {
		writeJSON(w, http.StatusConflict, conflict)
		return
	}
	result, err := tx.Exec(ctx, updateSQL, updateArgs...)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	if result.RowsAffected() != int64(count) {
		writeJSON(w, http.StatusConflict, conflict)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": len(ids)})
}

func (app *App) serviceCourseLinks(w http.ResponseWriter, r *http.Request, _ Session) {
	app.serviceLinkList(w, r, true)
}
func (app *App) serviceReviewLinks(w http.ResponseWriter, r *http.Request, _ Session) {
	app.serviceLinkList(w, r, false)
}
func (app *App) serviceLinkList(w http.ResponseWriter, r *http.Request, courses bool) {
	serviceID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid service ID", 400)
		return
	}
	var rows pgx.Rows
	if courses {
		rows, err = app.DB.Query(r.Context(), `SELECT c.id::text, c.name, c.moodle_course_id FROM management_service_courses sc JOIN management_courses c ON c.id=sc.course_id WHERE sc.service_id=$1 AND c.moodle_course_id > 1 ORDER BY c.name`, serviceID)
	} else {
		rows, err = app.DB.Query(r.Context(), `SELECT r.id::text, r.author, r.body FROM management_service_reviews sr JOIN management_reviews r ON r.id=sr.review_id WHERE sr.service_id=$1 ORDER BY r.created_at`, serviceID)
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		if courses {
			var id, name string
			var moodleID int
			if err := rows.Scan(&id, &name, &moodleID); err != nil {
				writeJSON(w, 503, map[string]string{"error": "database unavailable"})
				return
			}
			result = append(result, map[string]any{"id": id, "name": name, "moodle_course_id": moodleID, "url": moodleCourseURL(app.MoodleURL, moodleID)})
		} else {
			var id, author, body string
			if err := rows.Scan(&id, &author, &body); err != nil {
				writeJSON(w, 503, map[string]string{"error": "database unavailable"})
				return
			}
			result = append(result, map[string]any{"id": id, "author": author, "body": body})
		}
	}
	writeJSON(w, http.StatusOK, result)
}

func uuidList(value any) ([]uuid.UUID, error) {
	values, ok := value.([]any)
	if !ok {
		return nil, errors.New("expected UUID array")
	}
	result := make([]uuid.UUID, 0, len(values))
	for _, item := range values {
		id, err := uuid.Parse(stringValue(item))
		if err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, nil
}

func (app *App) replaceServiceReviews(w http.ResponseWriter, r *http.Request, _ Session) {
	app.replaceServiceLinks(w, r, false)
}

func (app *App) replaceServiceCourses(w http.ResponseWriter, r *http.Request, _ Session) {
	app.replaceServiceLinks(w, r, true)
}

func (app *App) replaceServiceLinks(w http.ResponseWriter, r *http.Request, courses bool) {
	serviceID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid service ID", 400)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	ids, err := uuidList(input["ids"])
	if err != nil {
		http.Error(w, "ids must be an array of UUIDs", 400)
		return
	}
	tx, err := app.DB.Begin(r.Context())
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	defer tx.Rollback(context.Background())
	if err := saveServiceLinks(r.Context(), tx, serviceID, ids, courses); err != nil {
		serviceSaveError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"error": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"service_id": serviceID.String(), "ids": ids})
}

func saveServiceLinks(ctx context.Context, tx pgx.Tx, serviceID uuid.UUID, ids []uuid.UUID, courses bool) error {
	table := "management_service_reviews"
	column := "review_id"
	if courses {
		table, column = "management_service_courses", "course_id"
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE service_id=$1`, serviceID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO `+table+` (service_id, `+column+`) SELECT $1, unnest($2::uuid[])`, serviceID, ids)
	return err
}

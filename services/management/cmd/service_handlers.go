package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (app *App) createService(w http.ResponseWriter, r *http.Request, _ Session) {
	app.saveService(w, r, uuid.New(), true)
}

func (app *App) updateService(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Некорректная услуга", http.StatusBadRequest)
		return
	}
	app.saveService(w, r, id, false)
}

func (app *App) saveService(w http.ResponseWriter, r *http.Request, id uuid.UUID, create bool) {
	input, imageURL, ok := app.decodeServiceInput(w, r)
	if !ok {
		return
	}
	removeUpload := true
	defer func() {
		if removeUpload {
			app.removeServiceImage(imageURL)
		}
	}()

	ctx := r.Context()
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		serviceSaveError(w, err)
		return
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `LOCK TABLE management_services IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		serviceSaveError(w, err)
		return
	}

	var title, shortDesc, fullDesc, image, categoryID, classID string
	var price, oldPrice, sortOrder int
	if !create {
		err := tx.QueryRow(ctx, `
			SELECT title, short_desc, full_desc, image, price, old_price, sort_order,
			       COALESCE(category_id::text, ''), COALESCE(class_id::text, '')
			FROM management_services WHERE id = $1`, id).
			Scan(&title, &shortDesc, &fullDesc, &image, &price, &oldPrice, &sortOrder, &categoryID, &classID)
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			serviceSaveError(w, err)
			return
		}
	}
	previousImage, previousCategory := image, categoryID
	for field, destination := range map[string]*string{
		"title": &title, "short_desc": &shortDesc, "full_desc": &fullDesc,
		"category_id": &categoryID, "class_id": &classID,
	} {
		if value, exists := input[field]; exists {
			*destination = strings.TrimSpace(stringValue(value))
		}
	}
	if imageURL != "" {
		image = imageURL
	} else if boolValue(input["remove_image"]) {
		image = ""
	}
	if value, exists := input["price"]; exists {
		price = intValue(value)
	}
	if value, exists := input["old_price"]; exists {
		oldPrice = intValue(value)
	}
	if title == "" || len(title) > 255 || price < 0 || oldPrice < 0 {
		http.Error(w, "Укажите название услуги и неотрицательные цены", http.StatusBadRequest)
		return
	}
	category, err := uuid.Parse(categoryID)
	if err != nil {
		http.Error(w, "Выберите категорию услуги", http.StatusBadRequest)
		return
	}
	if classID != "" {
		if _, err := uuid.Parse(classID); err != nil {
			http.Error(w, "Некорректный класс", http.StatusBadRequest)
			return
		}
	}
	if create || category.String() != previousCategory {
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(MAX(sort_order) + 1, 0)
			FROM management_services WHERE category_id = $1 AND archived_at IS NULL`, category).Scan(&sortOrder); err != nil {
			serviceSaveError(w, err)
			return
		}
	}

	args := []any{id, title, shortDesc, fullDesc, image, price, oldPrice, sortOrder, category, classID}
	status := http.StatusOK
	if create {
		_, err = tx.Exec(ctx, `
			INSERT INTO management_services (id, title, short_desc, full_desc, image, price, old_price, sort_order, category_id, class_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid)`, args...)
		status = http.StatusCreated
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE management_services
			SET title=$2, short_desc=$3, full_desc=$4, image=$5, price=$6, old_price=$7, sort_order=$8,
			    category_id=$9, class_id=NULLIF($10, '')::uuid, updated_at=now()
			WHERE id=$1`, args...)
	}
	if err != nil {
		serviceSaveError(w, err)
		return
	}
	for _, field := range []string{"course_ids", "review_ids"} {
		value, exists := input[field]
		if !exists {
			continue
		}
		ids, err := uuidList(value)
		if err != nil {
			http.Error(w, "Некорректный список связей услуги", http.StatusBadRequest)
			return
		}
		if err := saveServiceLinks(ctx, tx, id, ids, field == "course_ids"); err != nil {
			serviceSaveError(w, err)
			return
		}
	}
	// If the connection drops during COMMIT, PostgreSQL may have saved the
	// image reference. Leave the new file available in that case.
	removeUpload = false
	if err := tx.Commit(ctx); err != nil {
		serviceSaveError(w, err)
		return
	}
	if previousImage != image {
		app.removeServiceImage(previousImage)
	}
	writeJSON(w, status, map[string]string{"id": id.String()})
}

func serviceSaveError(w http.ResponseWriter, err error) {
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && (dbErr.Code == "23503" || dbErr.Code == "23505") {
		http.Error(w, "Проверьте выбранную категорию, класс и связи услуги", http.StatusConflict)
		return
	}
	slog.Warn("save catalog service", "error", err)
	http.Error(w, "Не удалось сохранить услугу", http.StatusServiceUnavailable)
}

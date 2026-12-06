package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type catalogServiceDTO struct {
	ID                  int                     `json:"id"`
	Title               string                  `json:"title"`
	OldPrice            int                     `json:"old_price"`
	Price               int                     `json:"price"`
	ShortDesc           string                  `json:"short_desc"`
	FullDesc            string                  `json:"full_desc"`
	Image               string                  `json:"image"`
	CategoryID          string                  `json:"category_id"`
	CategoryName        string                  `json:"category_name"`
	AllowRepeatPurchase bool                    `json:"allow_repeat_purchase"`
	Reviews             []catalogReviewJunction `json:"reviews"`
	Access              []catalogCourseJunction `json:"access"`
}

type catalogReviewJunction struct {
	Review catalogReviewDTO `json:"reviews_id"`
}

type catalogReviewDTO struct {
	ID     int    `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
	Link   string `json:"link"`
}

type catalogCourseJunction struct {
	Course catalogCourseDTO `json:"courses_id"`
}

type catalogCourseDTO struct {
	ID             int    `json:"id"`
	Name           string `json:"name"`
	MoodleCourseID int    `json:"moodle_course_id"`
}

type catalogHomepageDTO struct {
	PageTitle    string `json:"page_title"`
	HeroTitle    string `json:"hero_title"`
	HeroSubtitle string `json:"hero_subtitle"`
	HeroButton   string `json:"hero_button"`
	FooterTitle  string `json:"footer_title"`
	FooterDesc   string `json:"footer_desc"`
	ContactPhone string `json:"contact_phone"`
	ContactEmail string `json:"contact_email"`
}

func (app *App) catalogHomepage(w http.ResponseWriter, r *http.Request) {
	var homepage catalogHomepageDTO
	err := app.DB.QueryRow(r.Context(), `
		SELECT page_title, hero_title, hero_subtitle, hero_button, footer_title, footer_desc, contact_phone, contact_email
		FROM management_homepage WHERE id = true
	`).Scan(&homepage.PageTitle, &homepage.HeroTitle, &homepage.HeroSubtitle, &homepage.HeroButton,
		&homepage.FooterTitle, &homepage.FooterDesc, &homepage.ContactPhone, &homepage.ContactEmail)
	if err != nil {
		http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": homepage})
}

func (app *App) catalogServices(w http.ResponseWriter, r *http.Request) {
	rows, err := app.DB.Query(r.Context(), `
		SELECT s.id::text, s.legacy_id, s.title, s.old_price, s.price, s.short_desc, s.full_desc, s.image,
		       COALESCE(c.id::text, ''), COALESCE(c.name, ''), COALESCE(c.allow_repeat_purchase, true)
		FROM management_services s
		LEFT JOIN management_categories c ON c.id = s.category_id
		WHERE s.archived_at IS NULL
		ORDER BY c.sort_order NULLS LAST, c.name, c.id, s.sort_order, s.created_at, s.legacy_id
	`)
	if err != nil {
		http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
		return
	}
	// Read the base rows before loading relations. Keeping the result set open
	// while issuing nested pool queries can exhaust a small database pool and
	// made the catalog fail immediately after adding the first service.
	type baseService struct {
		internalID string
		service    catalogServiceDTO
	}
	base := make([]baseService, 0)
	for rows.Next() {
		var internalID string
		var service catalogServiceDTO
		if err := rows.Scan(&internalID, &service.ID, &service.Title, &service.OldPrice, &service.Price,
			&service.ShortDesc, &service.FullDesc, &service.Image, &service.CategoryID, &service.CategoryName, &service.AllowRepeatPurchase); err != nil {
			rows.Close()
			http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		base = append(base, baseService{internalID: internalID, service: service})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
		return
	}
	rows.Close()

	result := make([]catalogServiceDTO, 0, len(base))
	for _, item := range base {
		service := item.service
		service.Reviews, err = app.serviceReviews(r.Context(), item.internalID)
		if err != nil {
			slog.Error("load service reviews", "service_id", item.internalID, "error", err)
			http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		service.Access, err = app.serviceCourses(r.Context(), item.internalID)
		if err != nil {
			slog.Error("load service courses", "service_id", item.internalID, "error", err)
			http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		result = append(result, service)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": result})
}

func (app *App) catalogService(w http.ResponseWriter, r *http.Request) {
	legacyID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || legacyID <= 0 {
		http.Error(w, "Invalid service ID", http.StatusBadRequest)
		return
	}
	service, err := app.loadCatalogService(r.Context(), legacyID)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": service})
}

func (app *App) loadCatalogService(ctx context.Context, legacyID int) (catalogServiceDTO, error) {
	var internalID string
	var service catalogServiceDTO
	err := app.DB.QueryRow(ctx, `
		SELECT s.id::text, s.legacy_id, s.title, s.old_price, s.price, s.short_desc, s.full_desc, s.image,
		       COALESCE(c.id::text, ''), COALESCE(c.name, ''), COALESCE(c.allow_repeat_purchase, true)
		FROM management_services s
		LEFT JOIN management_categories c ON c.id = s.category_id
		WHERE s.legacy_id = $1 AND s.archived_at IS NULL
	`, legacyID).Scan(&internalID, &service.ID, &service.Title, &service.OldPrice, &service.Price,
		&service.ShortDesc, &service.FullDesc, &service.Image, &service.CategoryID, &service.CategoryName, &service.AllowRepeatPurchase)
	if err != nil {
		return service, err
	}
	service.Reviews, err = app.serviceReviews(ctx, internalID)
	if err != nil {
		return service, err
	}
	service.Access, err = app.serviceCourses(ctx, internalID)
	return service, err
}

func (app *App) serviceCourses(ctx context.Context, serviceID string) ([]catalogCourseJunction, error) {
	rows, err := app.DB.Query(ctx, `
		SELECT c.legacy_id, c.name, c.moodle_course_id
		FROM management_courses c
		JOIN management_service_courses sc ON sc.course_id = c.id
		WHERE sc.service_id = $1::uuid AND c.moodle_course_id > 1
		ORDER BY c.created_at, c.legacy_id
	`, serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []catalogCourseJunction{}
	for rows.Next() {
		var course catalogCourseDTO
		if err := rows.Scan(&course.ID, &course.Name, &course.MoodleCourseID); err != nil {
			return nil, err
		}
		result = append(result, catalogCourseJunction{Course: course})
	}
	return result, rows.Err()
}

func (app *App) serviceReviews(ctx context.Context, serviceID string) ([]catalogReviewJunction, error) {
	rows, err := app.DB.Query(ctx, `
		SELECT r.legacy_id, r.author, r.body, r.source_url
		FROM management_reviews r
		JOIN management_service_reviews sr ON sr.review_id = r.id
		WHERE sr.service_id = $1::uuid AND r.visible
		ORDER BY r.created_at, r.legacy_id
	`, serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []catalogReviewJunction{}
	for rows.Next() {
		var review catalogReviewDTO
		if err := rows.Scan(&review.ID, &review.Author, &review.Text, &review.Link); err != nil {
			return nil, err
		}
		result = append(result, catalogReviewJunction{Review: review})
	}
	return result, rows.Err()
}

func (app *App) catalogReviews(w http.ResponseWriter, r *http.Request) {
	rows, err := app.DB.Query(r.Context(), `
		SELECT legacy_id, author, body, source_url
		FROM management_reviews
		WHERE visible
		ORDER BY created_at, legacy_id
	`)
	if err != nil {
		http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	result := []catalogReviewDTO{}
	for rows.Next() {
		var review catalogReviewDTO
		if err := rows.Scan(&review.ID, &review.Author, &review.Text, &review.Link); err != nil {
			http.Error(w, "Catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		result = append(result, review)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": result})
}

type catalogOrderInput struct {
	ID              string      `json:"id"`
	ServiceID       int         `json:"service_id"`
	PaymentID       string      `json:"payment_id"`
	AccountID       string      `json:"account_id,omitempty"`
	Price           json.Number `json:"price"`
	CustomerEmail   string      `json:"customer_email"`
	CustomerName    string      `json:"customer_name"`
	CustomerSurname string      `json:"customer_surname"`
	PurchasedAt     *time.Time  `json:"purchased_at,omitempty"`
}

func catalogPrice(value json.Number) (int, error) {
	text := strings.TrimSpace(value.String())
	whole, fraction, hasFraction := strings.Cut(text, ".")
	if whole == "" || strings.HasPrefix(whole, "-") || (hasFraction && (fraction == "" || len(fraction) > 2)) {
		return 0, errors.New("invalid price")
	}
	for _, digit := range whole {
		if digit < '0' || digit > '9' {
			return 0, errors.New("invalid price")
		}
	}
	for _, digit := range fraction {
		if digit < '0' || digit > '9' {
			return 0, errors.New("invalid price")
		}
		if digit != '0' {
			return 0, errors.New("price must be expressed in whole rubles")
		}
	}
	price, err := strconv.Atoi(whole)
	if err != nil || price < 0 {
		return 0, errors.New("invalid price")
	}
	return price, nil
}

func updateCatalogBuyer(ctx context.Context, tx pgx.Tx, accountID, name, surname string, makesStudent bool) (*string, error) {
	var userID *string
	err := tx.QueryRow(ctx, `
		UPDATE management_users
		SET name = CASE WHEN name = '' THEN $2 ELSE name END,
		    surname = CASE WHEN surname = '' THEN $3 ELSE surname END,
		    business_type = CASE WHEN $4 THEN 'student' ELSE business_type END,
		    updated_at = now()
		WHERE id = NULLIF($1, '')::uuid
		RETURNING id::text
	`, accountID, name, surname, makesStudent).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return userID, err
}

func (app *App) internalAuthorized(r *http.Request) bool {
	if app.InternalToken == "" {
		return true
	}
	return r.Header.Get("Authorization") == "Bearer "+app.InternalToken
}

func (app *App) catalogCreateOrder(w http.ResponseWriter, r *http.Request) {
	if !app.internalAuthorized(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	var input catalogOrderInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.UseNumber()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "Invalid order", http.StatusBadRequest)
		return
	}
	orderID, err := uuid.Parse(input.ID)
	if err != nil || input.ServiceID <= 0 || input.Price == "" {
		http.Error(w, "Invalid order", http.StatusBadRequest)
		return
	}
	if input.AccountID != "" {
		if _, err := uuid.Parse(input.AccountID); err != nil {
			http.Error(w, "Invalid account", http.StatusBadRequest)
			return
		}
	}
	price, err := catalogPrice(input.Price)
	if err != nil {
		http.Error(w, "Invalid price", http.StatusBadRequest)
		return
	}
	_, err = normalizeEmail(input.CustomerEmail)
	if err != nil {
		http.Error(w, "Invalid email", http.StatusBadRequest)
		return
	}
	tx, err := app.DB.Begin(r.Context())
	if err != nil {
		http.Error(w, "Order unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback(context.Background())
	var serviceUUID, title, classID string
	var makesStudent bool
	if err = tx.QueryRow(r.Context(), `
		SELECT s.id::text, s.title, COALESCE(c.makes_student, false), COALESCE(s.class_id::text, '')
		FROM management_services s
		LEFT JOIN management_categories c ON c.id = s.category_id
		WHERE s.legacy_id = $1
	`, input.ServiceID).Scan(&serviceUUID, &title, &makesStudent, &classID); errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Service not found", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "Order unavailable", http.StatusServiceUnavailable)
		return
	}
	userID, err := updateCatalogBuyer(r.Context(), tx, input.AccountID, input.CustomerName, input.CustomerSurname, makesStudent)
	if err != nil {
		http.Error(w, "Participant unavailable", http.StatusServiceUnavailable)
		return
	}
	// The buyer update locks the account until commit. A retry of a known
	// order must not overwrite a class selected by a later purchase or edit.
	var knownOrder bool
	if userID != nil && classID != "" {
		err := tx.QueryRow(r.Context(), `
			SELECT EXISTS (SELECT 1 FROM management_orders WHERE id = $1 AND user_id IS NOT NULL)
		`, orderID).Scan(&knownOrder)
		if err != nil {
			http.Error(w, "Order unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	var purchasedAt time.Time
	err = tx.QueryRow(r.Context(), `
		INSERT INTO management_orders (
			id, user_id, service_id, legacy_service_id, service_title, service_price, payment_id, status, created_at
		) VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, 'SUCCESS', COALESCE($8::timestamptz, now()))
		ON CONFLICT (id) DO UPDATE SET
			user_id = COALESCE(management_orders.user_id, EXCLUDED.user_id),
			service_id = COALESCE(EXCLUDED.service_id, management_orders.service_id),
			legacy_service_id = EXCLUDED.legacy_service_id,
			service_title = EXCLUDED.service_title,
			service_price = EXCLUDED.service_price,
			payment_id = EXCLUDED.payment_id,
			status = EXCLUDED.status,
			updated_at = now()
		WHERE management_orders.user_id IS NULL OR management_orders.user_id IS NOT DISTINCT FROM EXCLUDED.user_id
		RETURNING created_at
	`, orderID, userID, serviceUUID, input.ServiceID, title, price, input.PaymentID, input.PurchasedAt).Scan(&purchasedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Order account does not match", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "Order unavailable", http.StatusServiceUnavailable)
		return
	}
	if userID != nil && classID != "" && !knownOrder {
		if _, err := tx.Exec(r.Context(), `
			UPDATE management_users SET class_id = $2::uuid, class_purchase_at = $3, class_purchase_order = $4
			WHERE id = $1::uuid AND (class_purchase_at IS NULL OR (class_purchase_at, class_purchase_order) < ($3, $4))
		`, *userID, classID, purchasedAt, orderID); err != nil {
			http.Error(w, "Participant unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		http.Error(w, "Order unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": input})
}

func (app *App) catalogOrder(w http.ResponseWriter, r *http.Request) {
	if !app.internalAuthorized(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid order ID", http.StatusBadRequest)
		return
	}
	var input catalogOrderInput
	err = app.DB.QueryRow(r.Context(), `
		SELECT id::text, COALESCE(legacy_service_id, 0), payment_id, service_price::text, COALESCE(user_id::text, ''), '', '', ''
		FROM management_orders WHERE id = $1
	`, id).Scan(&input.ID, &input.ServiceID, &input.PaymentID, &input.Price,
		&input.AccountID, &input.CustomerEmail, &input.CustomerName, &input.CustomerSurname)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Order unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": input})
}

func (app *App) catalogUpdateOrder(w http.ResponseWriter, r *http.Request) {
	if !app.internalAuthorized(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid order ID", http.StatusBadRequest)
		return
	}
	var patch struct {
		Price json.Number `json:"price"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.UseNumber()
	if err := decoder.Decode(&patch); err != nil || patch.Price == "" {
		http.Error(w, "Invalid order", http.StatusBadRequest)
		return
	}
	price, err := catalogPrice(patch.Price)
	if err != nil {
		http.Error(w, "Invalid price", http.StatusBadRequest)
		return
	}
	tag, err := app.DB.Exec(r.Context(), `UPDATE management_orders SET service_price = $1, updated_at = now() WHERE id = $2`, price, id)
	if err != nil {
		http.Error(w, "Order unavailable", http.StatusServiceUnavailable)
		return
	}
	if tag.RowsAffected() == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"id": id.String(), "price": price}})
}

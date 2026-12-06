package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCategoryMigrationMergesCourseServicesAndKeepsOwnerChanges(t *testing.T) {
	db := managementTestDB(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `
		ALTER TABLE management_categories DROP COLUMN sort_order;
		DELETE FROM management_categories;
		INSERT INTO management_categories (id, name, makes_student, requires_group)
		SELECT gen_random_uuid(), name, true, name <> 'сеанс'
		FROM unnest(ARRAY['1+2', '3+4', '5', 'сеанс']) AS categories(name);
		INSERT INTO management_services (id, title, category_id)
		SELECT gen_random_uuid(), name, id FROM management_categories;`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var courseCount, sessionCount int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE name = 'Курс' AND requires_group AND makes_student),
		       count(*) FILTER (WHERE name = 'Сеанс')
		FROM management_services JOIN management_categories ON management_categories.id = category_id`,
	).Scan(&courseCount, &sessionCount); err != nil || courseCount != 3 || sessionCount != 1 {
		t.Fatalf("migration did not preserve service links: courses=%d sessions=%d err=%v", courseCount, sessionCount, err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM management_categories WHERE name = 'Марафон'; UPDATE management_categories SET sort_order = 42 WHERE name = 'Курс';`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var exists bool
	var order int
	if err := db.QueryRow(ctx, `
		SELECT EXISTS(SELECT FROM management_categories WHERE name IN ('Марафон', '1+2', '3+4', '5')),
		       sort_order FROM management_categories WHERE name = 'Курс'`,
	).Scan(&exists, &order); err != nil || exists || order != 42 {
		t.Fatalf("restart reset categories or sort order: exists=%v order=%d err=%v", exists, order, err)
	}
}

func TestServiceImagesAndCategoryOrder(t *testing.T) {
	db := managementTestDB(t)
	app := &App{DB: db, ServiceImagesDir: t.TempDir(), SessionTTL: time.Hour}
	ctx := t.Context()
	owner := uuid.NewString()
	if _, err := db.Exec(ctx, `INSERT INTO management_users (id, email, role, password_hash) VALUES ($1, 'catalog@example.test', 'owner', '')`, owner); err != nil {
		t.Fatal(err)
	}
	session, err := app.createSession(ctx, db, owner)
	if err != nil {
		t.Fatal(err)
	}
	var csrf string
	if err := db.QueryRow(ctx, `SELECT csrf FROM management_sessions WHERE user_id = $1`, owner).Scan(&csrf); err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	request := func(method, path, bodyType string, body []byte, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", bodyType)
		req.Header.Set("X-CSRF-Token", token)
		req.AddCookie(&http.Cookie{Name: "management_session", Value: session})
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, response.Code, want, response.Body)
		}
		return response
	}
	const services = "/api/v1/owner/services"
	const categories = "/api/v1/owner/categories"
	var categoryRows []struct{ ID, Name string }
	response := request("GET", categories, "", nil, "", 200)
	if err := json.Unmarshal(response.Body.Bytes(), &categoryRows); err != nil || len(categoryRows) < 2 {
		t.Fatalf("categories unavailable: %v", err)
	}
	course, marathon := categoryRows[0].ID, categoryRows[1].ID
	var picture bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&picture, image.NewNRGBA(image.Rect(0, 0, 1250, 1250))); err != nil {
		t.Fatal(err)
	}
	if picture.Len() < 4<<20 {
		t.Fatal("image fixture should exceed the previous upload limit")
	}
	metadata := func(title, category, extra string) string {
		return `{"title":"` + title + `","category_id":"` + category + `","price":5000` + extra + `}`
	}
	newImageService := metadata("Программа", course, "")
	body, bodyType := serviceImageForm(t, newImageService, picture.Bytes())
	request("POST", services, bodyType, body, "", 403)
	response = request("POST", services, bodyType, body, csrf, 201)
	var created struct{ ID string }
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	var originalImage string
	if err := db.QueryRow(ctx, `SELECT image FROM management_services WHERE id = $1`, created.ID).Scan(&originalImage); err != nil {
		t.Fatal(err)
	}
	response = request("GET", originalImage, "", nil, "", 200)
	if response.Header().Get("Content-Type") != "image/png" || !bytes.Equal(response.Body.Bytes(), picture.Bytes()) {
		t.Fatal("downloaded image differs from uploaded file")
	}
	body, bodyType = serviceImageForm(t, newImageService, []byte("<svg><script/></svg>"))
	request("PATCH", services+"/"+created.ID, bodyType, body, csrf, 415)

	body, bodyType = serviceImageForm(t, metadata("Тест связей", course, `,"course_ids":["`+uuid.NewString()+`"]`), picture.Bytes())
	request("PATCH", services+"/"+created.ID, bodyType, body, csrf, 409)
	entries, err := os.ReadDir(app.ServiceImagesDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("failed save left an image behind: %v, %v", entries, err)
	}
	var title, imageURL string
	if err := db.QueryRow(ctx, `SELECT title, image FROM management_services WHERE id = $1`, created.ID).Scan(&title, &imageURL); err != nil || title != "Программа" || imageURL != originalImage {
		t.Fatalf("failed save changed the service: %q %q %v", title, imageURL, err)
	}

	body, bodyType = serviceImageForm(t, newImageService, picture.Bytes())
	request("PATCH", services+"/"+created.ID, bodyType, body, csrf, 200)
	request("GET", originalImage, "", nil, "", 404)
	if _, err := os.Stat(filepath.Join(app.ServiceImagesDir, filepath.Base(originalImage))); !os.IsNotExist(err) {
		t.Fatalf("replaced image was not removed: %v", err)
	}
	request("POST", services, "application/json", []byte(metadata("Марафон", marathon, "")), csrf, 201)
	categoryRows[0], categoryRows[1] = categoryRows[1], categoryRows[0]
	var ids []string
	for _, category := range categoryRows {
		ids = append(ids, category.ID)
	}
	order, err := json.Marshal(map[string][]string{"ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	request("PATCH", categories+"/reorder", "application/json", order, csrf, 200)
	request("PATCH", services+"/reorder", "application/json", []byte(`{"category_id":"`+marathon+`","ids":["`+created.ID+`"]}`), csrf, 409)
	request("PATCH", services+"/reorder", "application/json", []byte(`{"category_id":"`+course+`","ids":["`+created.ID+`"]}`), csrf, 200)
	response = request("GET", "/items/services", "", nil, "", 200)
	var result struct{ Data []catalogServiceDTO }
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Data) != 2 ||
		result.Data[0].CategoryID != marathon || result.Data[1].CategoryID != course ||
		!strings.HasPrefix(result.Data[1].Image, serviceImagePrefix) {
		t.Fatalf("unexpected public order or image: %s (%v)", response.Body, err)
	}
}

func serviceImageForm(t *testing.T, metadata string, data []byte) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("service", metadata); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("image", "fixture.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

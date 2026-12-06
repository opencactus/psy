package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHasRole(t *testing.T) {
	if !hasRole("owner", "methodist", "owner") {
		t.Fatal("owner role was rejected")
	}
	if hasRole("participant", "owner", "methodist") {
		t.Fatal("participant role was accepted as staff")
	}
}

func TestNormalizeEmail(t *testing.T) {
	if got, err := normalizeEmail(" User@Example.com "); err != nil || got != "user@example.com" {
		t.Fatalf("unexpected normalized email %q, %v", got, err)
	}
	if _, err := normalizeEmail("user@example.com\nbcc@example.com"); err == nil {
		t.Fatal("header injection accepted")
	}
}

func TestInternalAuthorization(t *testing.T) {
	app := &App{InternalToken: "secret"}
	req := httptest.NewRequest("GET", "/items/orders/1", nil)
	if app.internalAuthorized(req) {
		t.Fatal("request without token was accepted")
	}
	req.Header.Set("Authorization", "Bearer secret")
	if !app.internalAuthorized(req) {
		t.Fatal("valid internal token was rejected")
	}
}

func TestDeleteCategoryRejectsInvalidIDWithActionableError(t *testing.T) {
	app := &App{}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/owner/categories/not-a-uuid", nil)
	app.deleteCategory(response, request, Session{Role: "owner"})
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "Некорректный идентификатор категории") {
		t.Fatalf("missing actionable error: %s", response.Body.String())
	}
}

func TestLoginPageRendersRegistrationLink(t *testing.T) {
	app := &App{DemoAuth: true}
	response := httptest.NewRecorder()
	app.loginPage(response, httptest.NewRequest("GET", "/office/login", nil))
	if response.Code != 200 {
		t.Fatalf("status=%d", response.Code)
	}
	if !strings.Contains(response.Body.String(), "/office/register") {
		t.Fatal("registration link missing")
	}
	for _, marker := range []string{"data-auth-dialog", "/static/auth.js?v=cabinet-20261129"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Fatalf("login error modal marker %q missing", marker)
		}
	}
}

func TestDashboardPageRendersRoleSpecificContent(t *testing.T) {
	for _, test := range []struct {
		name string
		role string
		want string
	}{
		{name: "owner", role: "owner", want: "Потоки"},
		{name: "participant", role: "participant", want: "Мои группы"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			session := Session{Email: "user@example.com", Name: "Демо", Role: test.role, CSRF: "csrf"}
			if err := DashboardPage(session).Render(t.Context(), response); err != nil {
				t.Fatalf("render dashboard: %v", err)
			}
			if !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("dashboard does not contain %q", test.want)
			}
		})
	}
}

func TestOwnerPageUsesHTMLTabsInsteadOfJSONLinks(t *testing.T) {
	response := httptest.NewRecorder()
	if err := OwnerPage(Session{Email: "owner@example.com", Role: "owner", CSRF: "csrf"}, "clients", "flows").Render(t.Context(), response); err != nil {
		t.Fatalf("render owner page: %v", err)
	}
	body := response.Body.String()
	for _, want := range []string{"/static/base.css", "/static/office.css", "/static/office.js?v=", defaultMoodleURL, "tab=clients", "tab=content", "tab=roles", "tab=organization", "Потоки"} {
		if !strings.Contains(body, want) {
			t.Fatalf("owner page does not contain %q", want)
		}
	}
	if strings.Contains(body, `href="/api/v1/owner/`) {
		t.Fatal("owner page exposes a JSON API link")
	}
	if strings.Contains(body, "/static/style.css") {
		t.Fatal("owner page loads the public homepage stylesheet")
	}
}

func TestManagementServesFrontendStylesheet(t *testing.T) {
	response := httptest.NewRecorder()
	app := &App{}
	app.routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/static/style.css", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d", response.Code)
	}
	for _, marker := range []string{".public-hero", ".public-account-link"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Fatalf("frontend stylesheet marker %q missing", marker)
		}
	}
}

func TestManagementServesOfficeStylesheet(t *testing.T) {
	response := httptest.NewRecorder()
	app := &App{}
	app.routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/static/office.css", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d", response.Code)
	}
	for _, marker := range []string{".office-form-actions", "@keyframes office-modal-in", "office-modal-out", ".office-review-text", "place-items: center", "border-radius: 0"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Fatalf("office stylesheet marker %q missing", marker)
		}
	}
}

func TestManagementServesCachedOfficeScript(t *testing.T) {
	app := &App{}
	for _, asset := range []struct {
		path   string
		marker string
	}{
		{path: "/static/office.js?v=cabinet-20261129", marker: "data-owner-dashboard"},
		{path: "/static/auth.js?v=cabinet-20261129", marker: "data-auth-dialog"},
	} {
		response := httptest.NewRecorder()
		app.routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, asset.path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s status=%d", asset.path, response.Code)
		}
		if !strings.Contains(response.Body.String(), asset.marker) {
			t.Fatalf("%s marker missing", asset.path)
		}
		if got := response.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("%s unexpected cache header %q", asset.path, got)
		}
	}
}

func TestContentPageContainsAllHomepageFieldsAndAnimatedModal(t *testing.T) {
	response := httptest.NewRecorder()
	if err := OwnerPage(Session{Email: "owner@example.com", Role: "owner", CSRF: "csrf"}, "content", "homepage").Render(t.Context(), response); err != nil {
		t.Fatalf("render content page: %v", err)
	}
	body := response.Body.String()
	for _, field := range []string{"page_title", "hero_title", "hero_subtitle", "hero_button", "footer_title", "footer_desc", "contact_phone", "contact_email"} {
		if !strings.Contains(body, `name="`+field+`"`) {
			t.Fatalf("homepage field %q missing", field)
		}
	}
	for _, marker := range []string{"data-office-modal", "/static/office.css"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("modal marker %q missing", marker)
		}
	}
	moodle := httptest.NewRecorder()
	if err := OwnerPage(Session{Email: "owner@example.com", Role: "owner", CSRF: "csrf"}, "content", "moodle").Render(t.Context(), moodle); err != nil {
		t.Fatalf("render Moodle page: %v", err)
	}
	for _, marker := range []string{"Курсы Moodle", "data-table=\"courses\"", "data-sync-moodle"} {
		if !strings.Contains(moodle.Body.String(), marker) {
			t.Fatalf("Moodle marker %q missing", marker)
		}
	}
	services := httptest.NewRecorder()
	if err := OwnerPage(Session{Email: "owner@example.com", Role: "owner", CSRF: "csrf"}, "content", "services").Render(t.Context(), services); err != nil {
		t.Fatalf("render services page: %v", err)
	}
	servicesBody := services.Body.String()
	for _, marker := range []string{"data-open-service-create", "data-open-service-archive", "data-sortable", "/static/office.js"} {
		if !strings.Contains(servicesBody, marker) {
			t.Fatalf("services marker %q missing", marker)
		}
	}
	if strings.Contains(servicesBody, `name="sort_order"`) {
		t.Fatal("service creation page must not expose sort_order input")
	}
	reviews := httptest.NewRecorder()
	if err := OwnerPage(Session{Email: "owner@example.com", Role: "owner", CSRF: "csrf"}, "content", "reviews").Render(t.Context(), reviews); err != nil {
		t.Fatalf("render reviews page: %v", err)
	}
	if !strings.Contains(reviews.Body.String(), `data-open-review-create`) {
		t.Fatal("reviews page does not expose modal create button")
	}
}

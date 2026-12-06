package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"psy/services/frontend/internal/views"
)

type testTransport func(*http.Request) (*http.Response, error)

func (transport testTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

type trackedBody struct {
	io.Reader
	closed bool
}

func (body *trackedBody) Close() error { body.closed = true; return nil }

func TestPollingClosesErrorResponseAndUsesRequestContext(t *testing.T) {
	body := &trackedBody{Reader: strings.NewReader("unavailable")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app := &FrontendApp{PaymentURL: "http://payment:3000", HTTPClient: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.Context() != ctx {
			t.Error("request context was not propagated")
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: body, Header: http.Header{}}, nil
	})}}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/orders/status?order_id=11111111-1111-4111-8111-111111111111", nil).WithContext(ctx)
	app.statusPollingHandler(response, request)
	if !body.closed || response.Code != http.StatusNoContent {
		t.Fatalf("closed=%v status=%d", body.closed, response.Code)
	}
}

func TestPollingRejectsInvalidIDBeforeCallingPayment(t *testing.T) {
	app := &FrontendApp{}
	response := httptest.NewRecorder()
	app.statusPollingHandler(response, httptest.NewRequest(http.MethodGet, "/orders/status?order_id=../../secret", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", response.Code)
	}
}

func TestFrontendCachesJavaScriptAssets(t *testing.T) {
	t.Chdir("..")
	app := &FrontendApp{}
	response := httptest.NewRecorder()
	app.routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/static/homepage.js?v=service-tabs-20261130", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d", response.Code)
	}
	if !strings.Contains(response.Body.String(), "data-account-link") {
		t.Fatal("homepage script marker missing")
	}
	if got := response.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected cache header %q", got)
	}
}

func TestServiceDialogOffersCheckoutOnlyForPaidServices(t *testing.T) {
	for _, test := range []struct {
		name  string
		price int
	}{
		{name: "paid service", price: 4500},
		{name: "contact only"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output strings.Builder
			dialog := views.ModalDescription(views.Service{ID: 7, Title: "Программа", Price: test.price}, "mailto:contact@example.test")
			if err := dialog.Render(t.Context(), &output); err != nil {
				t.Fatal(err)
			}
			body := output.String()
			if !strings.Contains(body, "Связаться") || !strings.Contains(body, "mailto:contact@example.test") || strings.Contains(body, "customer_") {
				t.Fatal("dialog must offer contact without collecting personal data")
			}
			for _, marker := range []string{"name=\"service_id\"", "name=\"idempotency_key\"", "/api/v1/payment/checkout", "Оплатить 4500 ₽"} {
				if strings.Contains(body, marker) != (test.price > 0) {
					t.Errorf("unexpected presence of %s", marker)
				}
			}
		})
	}
}

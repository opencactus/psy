package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestLogsAreStructuredAndOmitCustomerURLs(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(NewLogger("frontend", &output, "INFO"))
	defer slog.SetDefault(previous)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		RequestLogger(r.Context()).Info("order checked")
		w.WriteHeader(http.StatusNoContent)
	})
	response := httptest.NewRecorder()
	LogRequests(mux).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/orders/private-email?password=secret", nil))
	if response.Header().Get("X-Request-ID") == "" {
		t.Fatal("request ID missing")
	}
	if strings.Contains(output.String(), "private-email") || strings.Contains(output.String(), "secret") {
		t.Fatal("URL leaked into logs")
	}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"time", "level", "msg", "service", "request_id"} {
			if record[field] == nil {
				t.Errorf("field %s missing", field)
			}
		}
		if record["service"] != "frontend" || record["request_id"] != response.Header().Get("X-Request-ID") {
			t.Fatal("inconsistent service or request ID")
		}
	}
}

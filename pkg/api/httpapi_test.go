package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPAPIUpsertRetriesAnAlreadyCreatedItem(t *testing.T) {
	exists := false
	creates, patches := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing authorization")
		}
		switch r.Method {
		case http.MethodGet:
			if !exists {
				w.WriteHeader(http.StatusNotFound)
			} else {
				fmt.Fprint(w, `{"data":{"id":"order"}}`)
			}
		case http.MethodPost:
			exists = true
			creates++
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPatch:
			patches++
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	for range 2 {
		if err := UpsertJSON(context.Background(), server.Client(), server.URL, "orders", "order", "token", map[string]string{"id": "order"}); err != nil {
			t.Fatal(err)
		}
	}
	if creates != 1 || patches != 1 {
		t.Fatalf("creates=%d patches=%d", creates, patches)
	}
}

func TestHTTPAPIDoesNotCreateOnReadFailureOrExposeResponseBody(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		writes := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				writes++
			}
			http.Error(w, "secret response body", status)
		}))
		err := UpsertJSON(context.Background(), server.Client(), server.URL, "orders", "id", "token", nil)
		server.Close()
		if err == nil || writes != 0 {
			t.Fatalf("status=%d writes=%d error=%v", status, writes, err)
		}
	}
}

func TestFetchJSONHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchJSON[any](ctx, http.DefaultClient, "http://127.0.0.1:1", ""); err == nil {
		t.Fatal("canceled fetch succeeded")
	}
}

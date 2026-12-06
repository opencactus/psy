package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const MaxResponseBytes = 4 << 20

type APIResponse[T any] struct {
	Data T `json:"data"`
}

// HTTPError keeps the response status available to callers that can
// safely recover from a stale optional token (for example, public catalog
// reads). The response body is intentionally not retained.
type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("Upstream returned HTTP %d", e.StatusCode)
}

func FetchJSON[T any](ctx context.Context, client *http.Client, endpoint, token string) (T, error) {
	var zero T
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return zero, fmt.Errorf("create upstream request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return zero, fmt.Errorf("fetch upstream data: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return zero, &HTTPError{StatusCode: resp.StatusCode}
	}
	var envelope APIResponse[T]
	if err := json.NewDecoder(io.LimitReader(resp.Body, MaxResponseBytes)).Decode(&envelope); err != nil {
		return zero, fmt.Errorf("decode upstream response: %w", err)
	}
	return envelope.Data, nil
}

// UpsertJSON safely retries after a response or database commit was lost.
// Only a 404 allows creation; authorization and server errors must be retried.
func UpsertJSON(ctx context.Context, client *http.Client, baseURL, collection, id, token string, data any) error {
	endpoint := strings.TrimRight(baseURL, "/") + "/items/" + url.PathEscape(collection)
	itemURL := endpoint + "/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, itemURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("check upstream item: %w", err)
	}
	resp.Body.Close()
	method := http.MethodPatch
	switch resp.StatusCode {
	case http.StatusOK:
		endpoint = itemURL
	case http.StatusNotFound:
		method = http.MethodPost
	default:
		return fmt.Errorf("check upstream item: HTTP %d", resp.StatusCode)
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode upstream item: %w", err)
	}
	req, err = http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = client.Do(req)
	if err != nil {
		return fmt.Errorf("write upstream item: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("write upstream item: HTTP %d", resp.StatusCode)
	}
	return nil
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Amount struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

type ProviderPayment struct {
	ID           string            `json:"id"`
	Status       string            `json:"status"`
	Amount       Amount            `json:"amount"`
	Metadata     map[string]string `json:"metadata"`
	CapturedAt   *time.Time        `json:"captured_at"`
	Confirmation struct {
		URL string `json:"confirmation_url"`
	} `json:"confirmation"`
}

func (app *PaymentApp) providerRequest(ctx context.Context, method, path, key string, data any, result any) error {
	if app.PaymentsDisabled {
		return errors.New("payment provider is not configured")
	}
	var body io.Reader
	if data != nil {
		payload, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("encode provider request: %w", err)
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(app.ProviderURL, "/")+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(app.ShopID, app.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotence-Key", key)
	}
	resp, err := app.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("provider request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("provider returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result); err != nil {
		return errors.New("invalid provider response")
	}
	return nil
}

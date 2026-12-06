package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"log/slog"
	"net/http"
	"psy/pkg/api"
)

type ProviderRefund struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	PaymentID string `json:"payment_id"`
}

func (app *PaymentApp) refundHandler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+api.Env("PAYMENT_INTERNAL_TOKEN", "") {
		http.Error(w, "Forbidden", 403)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid order", 400)
		return
	}
	if err = app.refundOrder(r.Context(), id.String()); err != nil {
		slog.Error("refund failed", "error", err)
		http.Error(w, "Возврат пока не выполнен", 502)
		return
	}
	var status string
	if err := app.DB.QueryRow(r.Context(), `SELECT COALESCE(refund_status, '') FROM orders WHERE id = $1`, id).Scan(&status); err != nil {
		http.Error(w, "Возврат пока не выполнен", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
}
func (app *PaymentApp) refundOrder(ctx context.Context, orderID string) error {
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	order, err := scanOrder(tx.QueryRow(ctx, `SELECT `+orderColumns+`
		FROM orders
		WHERE id = $1
		FOR UPDATE
	`, orderID))
	if err != nil {
		return err
	}
	if order.Status != "SUCCESS" || order.PaymentID == "" {
		return errors.New("order is not refundable")
	}
	if order.RefundStatus == "succeeded" || order.RefundStatus == "pending" {
		return nil
	}
	var refund ProviderRefund
	body := map[string]any{"payment_id": order.PaymentID, "description": "Возврат заказа " + orderID, "amount": map[string]string{"value": order.Amount, "currency": "RUB"}}
	if err := app.providerRequest(ctx, http.MethodPost, "/refunds", "refund-"+orderID, body, &refund); err != nil {
		return err
	}
	if refund.PaymentID != "" && refund.PaymentID != order.PaymentID {
		return errors.New("refund payment mismatch")
	}
	if refund.Status == "canceled" {
		return errors.New("provider canceled refund")
	}
	if _, err = tx.Exec(ctx, `
		UPDATE orders
		SET refund_id = $1,
		    refund_status = $2,
		    updated_at = now()
		WHERE id = $3
	`, refund.ID, refund.Status, orderID); err != nil {
		return err
	}
	if refund.Status == "succeeded" {
		payload, _ := json.Marshal(api.RefundEvent{TransactionID: orderID, RefundID: refund.ID})
		if _, err = tx.Exec(ctx, `
			INSERT INTO payment_outbox (order_id, target, payload)
			VALUES ($1, 'refund', $2)
			ON CONFLICT DO NOTHING
		`, orderID, payload); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"psy/pkg/api"
)

type ManagementOrder struct {
	ID              string      `json:"id"`
	ServiceID       int         `json:"service_id"`
	PaymentID       string      `json:"payment_id"`
	AccountID       string      `json:"account_id,omitempty"`
	Price           json.Number `json:"price"`
	CustomerEmail   string      `json:"customer_email"`
	CustomerName    string      `json:"customer_name"`
	CustomerSurname string      `json:"customer_surname"`
	PurchasedAt     time.Time   `json:"purchased_at"`
}

func (app *PaymentApp) webhookHandler(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var hook struct {
		Event  string `json:"event"`
		Object struct {
			ID string `json:"id"`
		} `json:"object"`
	}
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&hook); err != nil {
		http.Error(w, "Invalid webhook", http.StatusBadRequest)
		return
	}
	if hook.Event != "payment.succeeded" && hook.Event != "payment.canceled" {
		if hook.Event == "refund.succeeded" || hook.Event == "refund.canceled" {
			id, err := uuid.Parse(hook.Object.ID)
			if err != nil {
				http.Error(w, "Invalid refund ID", http.StatusBadRequest)
				return
			}
			var refund ProviderRefund
			if err := app.providerRequest(r.Context(), http.MethodGet, "/refunds/"+url.PathEscape(id.String()), "", nil, &refund); err != nil {
				http.Error(w, "Refund verification unavailable", http.StatusServiceUnavailable)
				return
			}
			if err := app.recordRefund(r.Context(), refund); err != nil {
				http.Error(w, "Refund processing unavailable", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	id, err := uuid.Parse(hook.Object.ID)
	if err != nil {
		http.Error(w, "Invalid payment ID", http.StatusBadRequest)
		return
	}
	var payment ProviderPayment
	if err := app.providerRequest(r.Context(), http.MethodGet, "/payments/"+url.PathEscape(id.String()), "", nil, &payment); err != nil {
		api.RequestLogger(r.Context()).Error("verify payment failed", "payment_id", id.String(), "error", err)
		http.Error(w, "Payment verification unavailable", http.StatusServiceUnavailable)
		return
	}
	if payment.ID != id.String() {
		http.Error(w, "Payment ID mismatch", http.StatusBadRequest)
		return
	}
	if payment.Status != "succeeded" && payment.Status != "canceled" {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := app.recordPayment(r.Context(), payment); err != nil {
		api.RequestLogger(r.Context()).Error("record payment failed", "payment_id", id.String(), "error", err)
		http.Error(w, "Payment processing unavailable", http.StatusServiceUnavailable)
		return
	}
	// Acknowledge only after the status and both delivery jobs are durably committed.
	w.WriteHeader(http.StatusOK)
}

func (app *PaymentApp) recordRefund(ctx context.Context, refund ProviderRefund) error {
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	var orderID string
	if err = tx.QueryRow(ctx, `
		SELECT id::text
		FROM orders
		WHERE refund_id = $1
		FOR UPDATE
	`, refund.ID).Scan(&orderID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `
		UPDATE orders
		SET refund_status = $1,
		    updated_at = now()
		WHERE id = $2
	`, refund.Status, orderID); err != nil {
		return err
	}
	if refund.Status == "succeeded" {
		body, _ := json.Marshal(api.RefundEvent{TransactionID: orderID, RefundID: refund.ID})
		if _, err = tx.Exec(ctx, `
			INSERT INTO payment_outbox (order_id, target, payload)
			VALUES ($1, 'refund', $2)
			ON CONFLICT DO NOTHING
		`, orderID, body); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (app *PaymentApp) recordPayment(ctx context.Context, payment ProviderPayment) error {
	id, err := uuid.Parse(payment.Metadata["order_id"])
	if err != nil {
		return errors.New("provider payment has invalid order metadata")
	}
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	order, err := scanOrder(tx.QueryRow(ctx, `SELECT `+orderColumns+`
		FROM orders
		WHERE id = $1
		FOR UPDATE
	`, id.String()))
	if err != nil {
		return fmt.Errorf("lock order: %w", err)
	}
	if order.PaymentID != "" && order.PaymentID != payment.ID {
		return errors.New("payment does not belong to this order")
	}
	expected, err := amountCents(order.Amount)
	if err != nil {
		return err
	}
	actual, err := amountCents(payment.Amount.Value)
	if err != nil || actual != expected || payment.Amount.Currency != "RUB" {
		return errors.New("payment amount or currency mismatch")
	}
	if order.Status == "SUCCESS" {
		return tx.Commit(ctx)
	}
	status := "CANCELED"
	if payment.Status == "succeeded" {
		status = "SUCCESS"
	}
	if _, err := tx.Exec(ctx, `
		UPDATE orders
		SET status = $1,
		    yookassa_payment_id = $2,
		    updated_at = now()
		WHERE id = $3
	`, status, payment.ID, order.ID); err != nil {
		return err
	}
	if status == "SUCCESS" {
		purchasedAt := time.Now().UTC()
		if payment.CapturedAt != nil && !payment.CapturedAt.IsZero() {
			purchasedAt = payment.CapturedAt.UTC()
		}
		event := api.PaymentSuccessEvent{TransactionID: order.ID, PaymentID: payment.ID, ServiceID: order.ServiceID, AccountID: order.AccountID, ServiceTitle: order.Title, Amount: order.Amount,
			CustomerEmail: order.CustomerEmail, CustomerName: order.CustomerName, CustomerSurname: order.CustomerSurname, Status: status}
		purchase := ManagementOrder{ID: order.ID, PaymentID: payment.ID, ServiceID: order.ServiceID, AccountID: order.AccountID, Price: json.Number(order.Amount),
			CustomerEmail: order.CustomerEmail, CustomerName: order.CustomerName, CustomerSurname: order.CustomerSurname, PurchasedAt: purchasedAt}
		for target, payload := range map[string]any{"nats": event, "management": purchase} {
			body, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO payment_outbox (order_id, target, payload)
				VALUES ($1, $2, $3)
				ON CONFLICT (order_id, target) DO NOTHING
			`, order.ID, target, body); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	api.RequestLogger(ctx).Info("payment recorded", "transaction_id", order.ID, "payment_id", payment.ID, "status", status)
	return nil
}

func amountCents(value string) (int64, error) {
	whole, fraction, hasFraction := strings.Cut(value, ".")
	if whole == "" || len(fraction) > 2 || (hasFraction && fraction == "") {
		return 0, errors.New("invalid monetary amount")
	}
	for _, r := range whole + fraction {
		if r < '0' || r > '9' {
			return 0, errors.New("invalid monetary amount")
		}
	}
	amount, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || amount > 99999999 {
		return 0, errors.New("monetary amount exceeds supported range")
	}
	fraction += "00"
	cents, _ := strconv.ParseInt(fraction[:2], 10, 64)
	return amount*100 + cents, nil
}

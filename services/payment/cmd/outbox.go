package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
)

func (app *PaymentApp) runOutbox(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		for range 20 {
			if ctx.Err() != nil {
				return
			}
			pending, err := app.deliverNext(ctx)
			if err != nil && ctx.Err() == nil {
				slog.Error("outbox delivery failed", "error", err)
			}
			if err != nil || !pending {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (app *PaymentApp) deliverNext(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.Background())
	var id int64
	var orderID, target string
	var payload []byte
	var attempts int
	err = tx.QueryRow(ctx, `
		SELECT id, order_id::text, target, payload, attempts
		FROM payment_outbox
		WHERE delivered_at IS NULL
		    AND next_attempt_at <= now()
		ORDER BY next_attempt_at, id
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	`).Scan(&id, &orderID, &target, &payload, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch target {
	case "nats":
		_, err = app.JetStream.Publish(ctx, "billing.payment.success", payload, jetstream.WithMsgID("payment:"+orderID))
	case "refund":
		_, err = app.JetStream.Publish(ctx, "billing.refund.succeeded", payload, jetstream.WithMsgID("refund:"+orderID))
	case "management":
		err = api.UpsertJSON(ctx, app.HTTPClient, app.ManagementURL, "orders", orderID, app.ManagementToken, json.RawMessage(payload))
	default:
		err = fmt.Errorf("unknown outbox target %q", target)
	}
	if err != nil {
		retry := time.Second * time.Duration(1<<min(attempts+1, 8))
		if _, updateErr := tx.Exec(ctx, `
			UPDATE payment_outbox
			SET attempts = attempts + 1,
			    next_attempt_at = now() + $1::interval
			WHERE id = $2
		`, retry.String(), id); updateErr != nil {
			return true, updateErr
		}
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return true, commitErr
		}
		slog.Warn("outbox delivery deferred", "transaction_id", orderID, "target", target, "attempt", attempts+1, "retry_in_seconds", int(retry.Seconds()), "error", err)
		return true, nil
	}
	// Remove personal data after successful delivery; the row remains a receipt.
	if _, err := tx.Exec(ctx, `
		UPDATE payment_outbox
		SET delivered_at = now(),
		    payload = '{}'::jsonb
		WHERE id = $1
	`, id); err != nil {
		return true, err
	}
	if err := tx.Commit(ctx); err != nil {
		return true, err
	}
	slog.Info("outbox delivery completed", "transaction_id", orderID, "target", target)
	return true, nil
}

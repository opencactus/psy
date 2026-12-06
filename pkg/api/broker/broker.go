// Package broker centralizes durable consumer, retry, and shutdown behavior.
package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
)

var ErrInvalidEvent = errors.New("invalid event")

func Connect(ctx context.Context, service string) (*nats.Conn, jetstream.JetStream, error) {
	nc, err := nats.Connect(api.Env("NATS_URL", "nats://nats:4222"), nats.Name(service), nats.Timeout(5*time.Second))
	if err != nil {
		return nil, nil, fmt.Errorf("connect NATS: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for name, subject := range map[string]string{
		"BILLING":        "billing.>",
		"PROVISIONING":   "provisioning.>",
		"COMMUNICATIONS": "communications.>",
	} {
		if _, err := js.CreateOrUpdateStream(startup, jetstream.StreamConfig{Name: name, Subjects: []string{subject}}); err != nil {
			nc.Close()
			return nil, nil, fmt.Errorf("ensure %s stream: %w", name, err)
		}
	}
	return nc, js, nil
}

func OpenReceipts(ctx context.Context, js jetstream.JetStream, bucket string) (jetstream.KeyValue, error) {
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return js.CreateOrUpdateKeyValue(startup, jetstream.KeyValueConfig{Bucket: bucket, Storage: jetstream.FileStorage, History: 1})
}

func Consume(ctx context.Context, js jetstream.JetStream, stream, durable, subject string, handle func(context.Context, []byte) error) error {
	return consume(ctx, js, stream, durable, subject, 1, handle)
}

// ConsumeIndependent keeps unrelated events available while a failed event waits
// for redelivery. The callback remains serial within the worker.
func ConsumeIndependent(ctx context.Context, js jetstream.JetStream, stream, durable, subject string, handle func(context.Context, []byte) error) error {
	return consume(ctx, js, stream, durable, subject, -1, handle)
}

func consume(ctx context.Context, js jetstream.JetStream, stream, durable, subject string, pending int, handle func(context.Context, []byte) error) error {
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	consumer, err := js.CreateOrUpdateConsumer(startup, stream, jetstream.ConsumerConfig{
		Durable: durable, FilterSubject: subject, AckPolicy: jetstream.AckExplicitPolicy,
		AckWait: 3 * time.Minute, MaxAckPending: pending, MaxDeliver: -1,
	})
	cancel()
	if err != nil {
		return fmt.Errorf("ensure consumer: %w", err)
	}
	workCtx, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()
	cc, err := consumer.Consume(func(msg jetstream.Msg) {
		logger := slog.Default().With("subject", subject)
		var envelope struct {
			TransactionID string `json:"transaction_id"`
		}
		if json.Unmarshal(msg.Data(), &envelope) == nil && api.ValidTransactionID(envelope.TransactionID) {
			logger = logger.With("transaction_id", envelope.TransactionID)
		}
		if metadata, err := msg.Metadata(); err == nil {
			logger = logger.With("attempt", metadata.NumDelivered)
		}
		operation, cancel := context.WithTimeout(workCtx, 2*time.Minute)
		defer cancel()
		err := handle(operation, msg.Data())
		if errors.Is(err, ErrInvalidEvent) {
			logger.Error("event rejected", "error", err)
			if ackErr := msg.Term(); ackErr != nil {
				logger.Warn("terminate event failed", "error", ackErr)
			}
			return
		}
		if err != nil {
			logger.Warn("event processing deferred", "retry_in_seconds", 30, "error", err)
			if ackErr := msg.NakWithDelay(30 * time.Second); ackErr != nil {
				logger.Warn("defer event failed", "error", ackErr)
			}
			return
		}
		if err := msg.Ack(); err != nil {
			logger.Warn("acknowledge event failed", "error", err)
		}
	}, jetstream.PullMaxMessages(1))
	if err != nil {
		return fmt.Errorf("consume events: %w", err)
	}
	defer cc.Stop()
	slog.Info("service started", "subject", subject)
	<-ctx.Done()
	slog.Info("service stopping")
	cc.Drain()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-cc.Closed():
	case <-timer.C:
		cancelWork()
		return errors.New("consumer drain timed out")
	}
	return nil
}

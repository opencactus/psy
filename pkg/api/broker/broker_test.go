package broker

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestDurableConsumerRejectsMalformedEventsAndDrains(t *testing.T) {
	endpoint := os.Getenv("TEST_NATS_URL")
	if endpoint == "" {
		t.Skip("set TEST_NATS_URL to an isolated NATS with JetStream")
	}
	t.Setenv("NATS_URL", endpoint)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	nc, js, err := Connect(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	name := fmt.Sprintf("test_%d", time.Now().UnixNano())
	subject := "billing." + name
	t.Cleanup(func() { js.DeleteConsumer(context.Background(), "BILLING", name) })
	if _, err := js.Publish(ctx, subject, []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	if _, err := js.Publish(ctx, subject, []byte("valid")); err != nil {
		t.Fatal(err)
	}
	consumerCtx, stop := context.WithCancel(ctx)
	defer stop()
	processed := make(chan string, 2)
	done := make(chan error, 1)
	go func() {
		done <- Consume(consumerCtx, js, "BILLING", name, subject, func(_ context.Context, data []byte) error {
			processed <- string(data)
			if string(data) == "invalid" {
				return ErrInvalidEvent
			}
			return nil
		})
	}()
	for _, expected := range []string{"invalid", "valid"} {
		select {
		case actual := <-processed:
			if actual != expected {
				t.Fatalf("got %s want %s", actual, expected)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	consumer, err := js.Consumer(ctx, "BILLING", name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := consumer.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.NumAckPending != 0 {
		t.Fatalf("unacknowledged events=%d", info.NumAckPending)
	}
	if info.Config.MaxDeliver != -1 || info.Config.MaxAckPending != 1 {
		t.Fatal("retry or concurrency configuration changed")
	}
}

func TestReceiptsSurviveReconnection(t *testing.T) {
	endpoint := os.Getenv("TEST_NATS_URL")
	if endpoint == "" {
		t.Skip("set TEST_NATS_URL to an isolated NATS with JetStream")
	}
	t.Setenv("NATS_URL", endpoint)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nc, js, err := Connect(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	bucket := fmt.Sprintf("TEST_%d", time.Now().UnixNano())
	kv, err := OpenReceipts(ctx, js, bucket)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kv.Put(ctx, "order.test", []byte("done")); err != nil {
		t.Fatal(err)
	}
	nc.Close()
	nc, js, err = Connect(ctx, "test-reconnected")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	defer js.DeleteKeyValue(context.Background(), bucket)
	kv, err = OpenReceipts(ctx, js, bucket)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := kv.Get(ctx, "order.test")
	if err != nil || string(entry.Value()) != "done" {
		t.Fatalf("receipt was lost: %v", err)
	}
}

func TestIndependentConsumerProcessesLaterEventWhileRetrying(t *testing.T) {
	endpoint := os.Getenv("TEST_NATS_URL")
	if endpoint == "" {
		t.Skip("set TEST_NATS_URL to an isolated NATS with JetStream")
	}
	t.Setenv("NATS_URL", endpoint)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	nc, js, err := Connect(ctx, "test-independent")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	name := fmt.Sprintf("independent_%d", time.Now().UnixNano())
	subject := "billing." + name
	for _, msg := range []string{"retry", "ready"} {
		if _, err := js.Publish(ctx, subject, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	processed := make(chan string, 2)
	finished := make(chan error, 1)
	go func() {
		finished <- ConsumeIndependent(ctx, js, "BILLING", name, subject, func(_ context.Context, data []byte) error {
			processed <- string(data)
			if string(data) == "retry" {
				return fmt.Errorf("temporary failure")
			}
			return nil
		})
	}()
	for _, expected := range []string{"retry", "ready"} {
		select {
		case got := <-processed:
			if got != expected {
				t.Fatalf("processed %q, want %q", got, expected)
			}
		case <-ctx.Done():
			t.Fatal("an error on the first event blocked the next event")
		}
	}
	stop()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

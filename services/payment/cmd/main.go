package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
)

type PaymentApp struct {
	PaymentsDisabled bool
	URL              string
	ManagementURL    string
	ManagementToken  string
	ShopID           string
	SecretKey        string
	ProviderURL      string
	JetStream        jetstream.JetStream
	DB               *pgxpool.Pool
	HTTPClient       *http.Client
}

func main() {
	api.SetupLogger("payment")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var err error
	if len(os.Args) > 1 {
		err = databaseCommand(ctx, os.Args[1:])
	} else {
		err = run(ctx)
	}
	if err != nil {
		slog.Error("service failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if err := api.RequireEnv("URL"); err != nil {
		return err
	}
	catalogURL := os.Getenv("MANAGEMENT_INTERNAL_URL")
	catalogToken := os.Getenv("MANAGEMENT_INTERNAL_TOKEN")
	if catalogURL == "" {
		return fmt.Errorf("MANAGEMENT_INTERNAL_URL is required")
	}
	demo := strings.EqualFold(api.Env("DEMO_AUTH", "false"), "true") || api.Env("DEMO_AUTH", "") == "1"
	if !demo {
		if err := api.RequireEnv("YOOKASSA_SHOP_ID", "YOOKASSA_SECRET_KEY"); err != nil {
			return err
		}
	}
	shopID, secretKey := os.Getenv("YOOKASSA_SHOP_ID"), os.Getenv("YOOKASSA_SECRET_KEY")
	if !demo && catalogToken == "" {
		return fmt.Errorf("MANAGEMENT_INTERNAL_TOKEN is required when DEMO_AUTH is false")
	}
	pool, err := openDatabase(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	startupCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := migrate(startupCtx, pool); err != nil {
		return fmt.Errorf("migrate payment database: %w", err)
	}
	nc, err := nats.Connect(api.Env("NATS_URL", "nats://nats:4222"), nats.Name("payment"), nats.Timeout(5*time.Second))
	if err != nil {
		return fmt.Errorf("connect NATS: %w", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	if _, err := js.CreateOrUpdateStream(startupCtx, jetstream.StreamConfig{Name: "BILLING", Subjects: []string{"billing.>"}}); err != nil {
		return fmt.Errorf("ensure billing stream: %w", err)
	}
	app := &PaymentApp{
		URL: os.Getenv("URL"), ManagementURL: catalogURL, ManagementToken: catalogToken,
		ShopID: shopID, SecretKey: secretKey, PaymentsDisabled: shopID == "" || secretKey == "",
		ProviderURL: "https://api.yookassa.ru/v3", HTTPClient: &http.Client{Timeout: 15 * time.Second}, DB: pool, JetStream: js,
	}
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); app.runOutbox(workerCtx) }()
	defer func() { cancelWorker(); <-workerDone }()
	return api.Serve(ctx, ":3000", app.routes())
}

func (app *PaymentApp) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/payment/checkout", app.checkoutHandler)
	mux.HandleFunc("POST /api/v1/payment/webhook", app.webhookHandler)
	mux.HandleFunc("GET /internal/orders/{id}", app.orderStatusHandler)
	mux.HandleFunc("POST /internal/orders/{id}/refund", app.refundHandler)
	mux.HandleFunc("GET /internal/purchases", app.purchasesHandler)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := app.DB.Ping(ctx); err != nil {
			http.Error(w, "Database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"psy/pkg/api"
	"psy/services/frontend/internal/views"
)

type FrontendApp struct {
	CatalogURL       string
	CatalogPublicURL string
	PaymentURL       string
	HTTPClient       *http.Client
	ContactURL       string
}

func main() {
	api.SetupLogger("frontend")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("service failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	catalogURL := os.Getenv("MANAGEMENT_INTERNAL_URL")
	if catalogURL == "" {
		return fmt.Errorf("MANAGEMENT_INTERNAL_URL is required")
	}
	publicURL := api.Env("MANAGEMENT_PUBLIC_URL", api.Env("URL", ""))
	app := &FrontendApp{
		CatalogURL: catalogURL, CatalogPublicURL: publicURL,
		ContactURL: strings.TrimSpace(os.Getenv("PUBLIC_CONTACT_URL")),
		PaymentURL: api.Env("PAYMENT_INTERNAL_URL", "http://payment:3000"), HTTPClient: &http.Client{Timeout: 10 * time.Second},
	}
	return api.Serve(ctx, ":3001", app.routes())
}

func (app *FrontendApp) routes() http.Handler {
	mux := http.NewServeMux()
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.Dir("internal/static")))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".js") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		staticHandler.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /{$}", app.homepageHandler)
	mux.HandleFunc("GET /services/{id}/description", app.descriptionHandler)
	mux.HandleFunc("GET /orders/status", app.statusPollingHandler)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux
}

func (app *FrontendApp) homepageHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	orderID := r.URL.Query().Get("order_id")
	if orderID != "" {
		id, err := uuid.Parse(orderID)
		if err != nil {
			http.Error(w, "Invalid order ID", http.StatusBadRequest)
			return
		}
		orderID = id.String()
	}
	layout, err := api.FetchJSON[views.HomepageData](ctx, app.HTTPClient, app.CatalogURL+"/items/homepage", "")
	if err != nil {
		app.upstreamError(w, r, "fetch homepage", err)
		return
	}
	services, err := api.FetchJSON[[]views.Service](ctx, app.HTTPClient, app.CatalogURL+"/items/services?fields=*,reviews.reviews_id.*", "")
	if err != nil {
		app.upstreamError(w, r, "fetch services", err)
		return
	}
	reviews, err := api.FetchJSON[[]views.Review](ctx, app.HTTPClient, app.CatalogURL+"/items/reviews", "")
	if err != nil {
		app.upstreamError(w, r, "fetch reviews", err)
		return
	}
	homepage := &views.Homepage{CatalogURL: app.CatalogPublicURL, Services: services, Reviews: reviews, Data: layout}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := homepage.Index(orderID).Render(ctx, w); err != nil {
		api.RequestLogger(ctx).Error("render homepage failed", "error", err)
	}
}

func (app *FrontendApp) descriptionHandler(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		http.Error(w, "Invalid service ID", http.StatusBadRequest)
		return
	}
	endpoint := fmt.Sprintf("%s/items/services/%d?fields=*,reviews.reviews_id.*", app.CatalogURL, id)
	service, err := api.FetchJSON[views.Service](r.Context(), app.HTTPClient, endpoint, "")
	if err != nil {
		app.upstreamError(w, r, "fetch service", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := views.ModalDescription(service, app.ContactURL).Render(r.Context(), w); err != nil {
		api.RequestLogger(r.Context()).Error("render service failed", "error", err)
	}
}

func (app *FrontendApp) upstreamError(w http.ResponseWriter, r *http.Request, operation string, err error) {
	api.RequestLogger(r.Context()).Error("upstream request failed", "operation", operation, "error", err)
	http.Error(w, "Content temporarily unavailable", http.StatusBadGateway)
}

func (app *FrontendApp) statusPollingHandler(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.URL.Query().Get("order_id"))
	if err != nil {
		http.Error(w, "Invalid order ID", http.StatusBadRequest)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, app.PaymentURL+"/internal/orders/"+id.String(), nil)
	if err != nil {
		app.upstreamError(w, r, "create order status request", err)
		return
	}
	resp, err := app.HTTPClient.Do(req)
	if err != nil {
		api.RequestLogger(r.Context()).Warn("order status unavailable", "transaction_id", id.String(), "error", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		http.Error(w, "Order not found", http.StatusNotFound)
		return
	}
	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var data struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&data); err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	switch data.Status {
	case "SUCCESS":
		err = views.PaymentSuccessCard().Render(r.Context(), w)
	case "FAILED", "CANCELED":
		err = views.PaymentFailedCard().Render(r.Context(), w)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
	if err != nil {
		api.RequestLogger(r.Context()).Error("render payment status failed", "transaction_id", id.String(), "error", err)
	}
}

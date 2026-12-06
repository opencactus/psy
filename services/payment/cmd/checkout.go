package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"psy/pkg/api"
)

type Service struct {
	ID                  int    `json:"id"`
	Title               string `json:"title"`
	Price               int    `json:"price"`
	AllowRepeatPurchase *bool  `json:"allow_repeat_purchase"`
}

type CreatePaymentRequest struct {
	ServiceID       int
	AccountID       string
	CustomerEmail   string
	CustomerName    string
	CustomerSurname string
	IdempotencyKey  string
}

type Order struct {
	ID              string
	ServiceID       int
	AccountID       string
	CustomerEmail   string
	CustomerName    string
	CustomerSurname string
	Amount          string
	Title           string
	IdempotencyKey  string
	PaymentID       string
	ConfirmationURL string
	ReturnURL       string
	Status          string
	RefundStatus    string
	RefundID        string
	CreatedAt       time.Time
}

const orderColumns = `
	id::text,
	service_id,
	COALESCE(account_id::text, ''),
	customer_email,
	customer_name,
	COALESCE(customer_surname, ''),
	amount::text,
	service_title,
	idempotency_key::text,
	COALESCE(yookassa_payment_id, ''),
	COALESCE(confirmation_url, ''),
	return_url,
	status::text,
	COALESCE(refund_status, ''),
	COALESCE(refund_id, ''),
	created_at
`

func scanOrder(row pgx.Row) (Order, error) {
	var order Order
	err := row.Scan(&order.ID, &order.ServiceID, &order.AccountID, &order.CustomerEmail, &order.CustomerName,
		&order.CustomerSurname, &order.Amount, &order.Title,
		&order.IdempotencyKey, &order.PaymentID, &order.ConfirmationURL, &order.ReturnURL, &order.Status, &order.RefundStatus, &order.RefundID, &order.CreatedAt)
	return order, err
}

var errConflict = errors.New("idempotency key belongs to a different checkout")
var errRepeatPurchase = errors.New("повторная покупка этой услуги отключена")
var errCheckoutAuth = errors.New("checkout requires an authenticated account")

type managementSession struct {
	ID      string `json:"id"`
	Email   string `json:"email"`
	Name    string `json:"name"`
	Surname string `json:"surname"`
}

// checkoutAccount verifies the management session that is carried by the
// browser cookie. Payment requests are accepted only for a registered and
// authenticated personal account.
func (app *PaymentApp) checkoutAccount(r *http.Request) (managementSession, error) {
	cookie, err := r.Cookie("management_session")
	if err != nil || cookie.Value == "" || app.ManagementURL == "" {
		return managementSession{}, errCheckoutAuth
	}
	client := app.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	endpoint := strings.TrimRight(app.ManagementURL, "/") + "/api/v1/me"
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		return managementSession{}, errCheckoutAuth
	}
	req.Header.Set("Cookie", cookie.String())
	resp, err := client.Do(req)
	if err != nil {
		return managementSession{}, errCheckoutAuth
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return managementSession{}, errCheckoutAuth
	}
	var account managementSession
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&account); err != nil || account.Email == "" {
		return managementSession{}, errCheckoutAuth
	}
	if !api.ValidTransactionID(account.ID) {
		return managementSession{}, errCheckoutAuth
	}
	return account, nil
}

func (app *PaymentApp) fetchService(ctx context.Context, id int) (Service, error) {
	endpoint := fmt.Sprintf("%s/items/services/%d", app.ManagementURL, id)
	service, err := api.FetchJSON[Service](ctx, app.HTTPClient, endpoint, app.ManagementToken)
	if err == nil || app.ManagementToken == "" {
		return service, err
	}
	var statusErr *api.HTTPError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusUnauthorized {
		return service, err
	}
	// The public site already exposes the service catalog. A revoked optional
	// token must not make checkout unavailable while the catalog remains public.
	slog.Warn("Management token rejected; retrying public service read")
	return api.FetchJSON[Service](ctx, app.HTTPClient, endpoint, "")
}

func (app *PaymentApp) findOrCreateOrder(ctx context.Context, request CreatePaymentRequest) (Order, error) {
	const byKey = `SELECT ` + orderColumns + ` FROM orders WHERE idempotency_key = $1`
	order, err := scanOrder(app.DB.QueryRow(ctx, byKey, request.IdempotencyKey))
	if !errors.Is(err, pgx.ErrNoRows) {
		return matchCheckout(order, request, err)
	}

	service, err := app.fetchService(ctx, request.ServiceID)
	if err != nil {
		return Order{}, err
	}
	if service.ID != request.ServiceID || service.Price <= 0 || service.Title == "" {
		return Order{}, errors.New("service is not available for purchase")
	}
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return Order{}, err
	}
	defer tx.Rollback(context.Background())
	if service.AllowRepeatPurchase != nil && !*service.AllowRepeatPurchase {
		lockKey := fmt.Sprintf("checkout:%s:%d", request.AccountID, request.ServiceID)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return Order{}, err
		}
		order, err := scanOrder(tx.QueryRow(ctx, byKey, request.IdempotencyKey))
		if !errors.Is(err, pgx.ErrNoRows) {
			return matchCheckout(order, request, err)
		}
		order, err = scanOrder(tx.QueryRow(ctx, `
			SELECT `+orderColumns+` FROM orders WHERE account_id = NULLIF($1, '')::uuid AND service_id = $2
			  AND status IN ('PENDING', 'SUCCESS') AND refund_status <> 'succeeded'
			ORDER BY (status = 'SUCCESS') DESC, created_at DESC LIMIT 1
		`, request.AccountID, request.ServiceID))
		if err == nil {
			if order.Status == "SUCCESS" {
				return Order{}, errRepeatPurchase
			}
			return matchCheckout(order, request, nil)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Order{}, err
		}
	}

	id := uuid.NewString()
	if _, err := tx.Exec(ctx, `
		INSERT INTO orders (id, service_id, account_id, customer_email, customer_name,
		                    customer_surname, amount, service_title, idempotency_key, return_url)
		VALUES ($1, $2, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (idempotency_key) DO NOTHING
	`, id, request.ServiceID, request.AccountID, request.CustomerEmail, request.CustomerName,
		request.CustomerSurname, strconv.Itoa(service.Price), service.Title, request.IdempotencyKey, app.URL+"/?order_id="+id); err != nil {
		return Order{}, fmt.Errorf("create order: %w", err)
	}
	order, err = scanOrder(tx.QueryRow(ctx, byKey, request.IdempotencyKey))
	if err == nil {
		err = tx.Commit(ctx)
	}
	return matchCheckout(order, request, err)
}

func matchCheckout(order Order, request CreatePaymentRequest, err error) (Order, error) {
	if err != nil {
		return Order{}, err
	}
	if order.ServiceID != request.ServiceID || order.AccountID != request.AccountID ||
		order.CustomerEmail != request.CustomerEmail || order.CustomerName != request.CustomerName || order.CustomerSurname != request.CustomerSurname {
		return Order{}, errConflict
	}
	return order, nil
}

func (app *PaymentApp) processPayment(ctx context.Context, request CreatePaymentRequest) (string, error) {
	order, err := app.findOrCreateOrder(ctx, request)
	if err != nil {
		return "", err
	}
	if order.Status != "PENDING" {
		return app.URL + "/?order_id=" + order.ID, nil
	}
	if order.ConfirmationURL != "" {
		return order.ConfirmationURL, nil
	}
	if order.PaymentID == "" && (order.Title == "" || order.ReturnURL == "" || time.Since(order.CreatedAt) > 12*time.Hour) {
		return "", errors.New("checkout requires manual payment reconciliation before retry")
	}
	// Reuse both the provider key and the exact stored request after a timeout.
	// The transaction ID, price and title must not change between attempts.
	payload := struct {
		Amount       Amount `json:"amount"`
		Capture      bool   `json:"capture"`
		Confirmation struct {
			Type      string `json:"type"`
			ReturnURL string `json:"return_url"`
		} `json:"confirmation"`
		Description string            `json:"description"`
		Metadata    map[string]string `json:"metadata"`
	}{Amount: Amount{Value: order.Amount, Currency: "RUB"}, Capture: true, Description: order.Title, Metadata: map[string]string{"order_id": order.ID}}
	payload.Confirmation.Type = "redirect"
	payload.Confirmation.ReturnURL = order.ReturnURL
	var payment ProviderPayment
	if order.PaymentID != "" {
		err = app.providerRequest(ctx, http.MethodGet, "/payments/"+url.PathEscape(order.PaymentID), "", nil, &payment)
	} else {
		err = app.providerRequest(ctx, http.MethodPost, "/payments", order.IdempotencyKey, payload, &payment)
	}
	if err != nil {
		return "", err
	}
	if _, err := uuid.Parse(payment.ID); err != nil {
		return "", errors.New("provider returned an invalid payment ID")
	}
	if payment.Status == "succeeded" || payment.Status == "canceled" {
		if err := app.recordPayment(ctx, payment); err != nil {
			return "", err
		}
		return app.URL + "/?order_id=" + order.ID, nil
	}
	confirmation, err := url.Parse(payment.Confirmation.URL)
	if err != nil || confirmation.Scheme != "https" || confirmation.Host == "" {
		return "", errors.New("provider returned an invalid confirmation URL")
	}
	_, err = app.DB.Exec(ctx, `
		UPDATE orders
		SET yookassa_payment_id = $1,
		    confirmation_url = $2,
		    updated_at = now()
		WHERE id = $3
	`, payment.ID, confirmation.String(), order.ID)
	if err != nil {
		return "", fmt.Errorf("save provider payment: %w", err)
	}
	api.RequestLogger(ctx).Info("checkout created", "transaction_id", order.ID, "payment_id", payment.ID)
	return confirmation.String(), nil
}

func (app *PaymentApp) checkoutHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if app.PaymentsDisabled {
		http.Error(w, "Оплата пока не настроена.", http.StatusServiceUnavailable)
		return
	}
	account, err := app.checkoutAccount(r)
	if err != nil {
		http.Error(w, "Для оплаты зарегистрируйтесь и войдите в личный кабинет", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Не удалось прочитать данные покупки", http.StatusBadRequest)
		return
	}
	serviceID, err := strconv.Atoi(r.PostForm.Get("service_id"))
	if err != nil || serviceID <= 0 {
		http.Error(w, "Услуга недоступна для оплаты", http.StatusBadRequest)
		return
	}
	key, err := uuid.Parse(r.PostForm.Get("idempotency_key"))
	if err != nil {
		http.Error(w, "Откройте окно покупки заново", http.StatusBadRequest)
		return
	}
	request := CreatePaymentRequest{
		ServiceID: serviceID, AccountID: account.ID, IdempotencyKey: key.String(),
		CustomerEmail:   strings.ToLower(strings.TrimSpace(account.Email)),
		CustomerName:    strings.TrimSpace(account.Name),
		CustomerSurname: strings.TrimSpace(account.Surname),
	}
	address, err := mail.ParseAddress(request.CustomerEmail)
	if err != nil || address.Address != request.CustomerEmail || len(request.CustomerEmail) > 255 ||
		request.CustomerName == "" || len(request.CustomerName) > 255 || request.CustomerSurname == "" || len(request.CustomerSurname) > 255 {
		http.Error(w, "Для оплаты нужен аккаунт с именем, фамилией и адресом электронной почты", http.StatusBadRequest)
		return
	}
	paymentURL, err := app.processPayment(r.Context(), request)
	if errors.Is(err, errRepeatPurchase) {
		http.Error(w, "Вы уже приобрели эту услугу. Повторная покупка отключена.", http.StatusUnprocessableEntity)
		return
	}
	if errors.Is(err, errConflict) {
		http.Error(w, "Данные покупки изменились. Откройте окно покупки заново", http.StatusConflict)
		return
	}
	if err != nil {
		api.RequestLogger(r.Context()).Error("checkout failed", "error", err)
		http.Error(w, "Не удалось начать оплату. Попробуйте ещё раз", http.StatusBadGateway)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", paymentURL)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, paymentURL, http.StatusSeeOther)
}

func (app *PaymentApp) orderStatusHandler(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid order ID", http.StatusBadRequest)
		return
	}
	var status string
	err = app.DB.QueryRow(r.Context(), `
		SELECT status::text
		FROM orders
		WHERE id = $1
	`, id.String()).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Order not found", http.StatusNotFound)
		return
	}
	if err != nil {
		api.RequestLogger(r.Context()).Error("read order status failed", "transaction_id", id.String(), "error", err)
		http.Error(w, "Order status unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(map[string]string{"status": status}); err != nil {
		api.RequestLogger(r.Context()).Warn("write order status failed", "error", err)
	}
}

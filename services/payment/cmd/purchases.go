package main

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"psy/pkg/api"
)

func (app *PaymentApp) purchasesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+api.Env("PAYMENT_INTERNAL_TOKEN", "") {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	after := r.URL.Query().Get("after")
	if after != "" {
		if _, err := uuid.Parse(after); err != nil {
			http.Error(w, "Invalid cursor", 400)
			return
		}
	}
	rows, err := app.DB.Query(r.Context(), `
		SELECT id::text, COALESCE(yookassa_payment_id, ''), service_id, COALESCE(account_id::text, ''), service_title, amount,
		    customer_email, customer_name, COALESCE(customer_surname, ''), COALESCE(refund_status, '')
		FROM orders
		WHERE status = 'SUCCESS'
		    AND ($1 = '' OR id::text > $1)
		ORDER BY id
		LIMIT 100
	`, after)
	if err != nil {
		http.Error(w, "Database unavailable", 503)
		return
	}
	defer rows.Close()
	type record struct {
		api.PaymentSuccessEvent
		RefundStatus string `json:"refund_status"`
	}
	result := []record{}
	for rows.Next() {
		var x record
		if err := rows.Scan(&x.TransactionID, &x.PaymentID, &x.ServiceID, &x.AccountID, &x.ServiceTitle, &x.Amount, &x.CustomerEmail, &x.CustomerName, &x.CustomerSurname, &x.RefundStatus); err != nil {
			http.Error(w, "Database unavailable", 503)
			return
		}
		x.Status = "SUCCESS"
		result = append(result, x)
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "Database unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

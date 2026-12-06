package api

import (
	"encoding/json"
	"testing"
)

func TestPaymentSuccessEventV2JSONIsAdditive(t *testing.T) {
	legacy := []byte("{\"transaction_id\":\"11111111-1111-1111-1111-111111111111\",\"customer_email\":\"user@example.com\",\"status\":\"SUCCESS\"}")
	var event PaymentSuccessEventV2
	if err := json.Unmarshal(legacy, &event); err != nil {
		t.Fatal(err)
	}
	if event.AccountID != "" || event.Category != "" {
		t.Fatal("legacy payload unexpectedly populated new fields")
	}
	event.AccountID = "22222222-2222-2222-2222-222222222222"
	event.Category = "course"
	if err := event.Validate(); err != nil {
		t.Fatalf("new payload rejected: %v", err)
	}
}

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIntValueParsesFormValues(t *testing.T) {
	for input, want := range map[any]int{
		"12500":     12500,
		"  75 ":     75,
		float64(42): 42,
	} {
		if got := intValue(input); got != want {
			t.Errorf("intValue(%v) = %d, want %d", input, got, want)
		}
	}
}

func TestOwnerParticipantPurchasesRejectsInvalidID(t *testing.T) {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/owner/participants/not-a-uuid/purchases", nil)
	(&App{}).ownerParticipantPurchases(response, request, Session{Role: "owner"})
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, body=%s", response.Code, response.Body.String())
	}
}

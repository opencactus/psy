package main

import (
	"encoding/json"
	"testing"
)

func TestCatalogPriceAcceptsProviderWholeRubles(t *testing.T) {
	for _, value := range []string{"1200", "1200.0", "1200.00"} {
		got, err := catalogPrice(json.Number(value))
		if err != nil || got != 1200 {
			t.Fatalf("catalogPrice(%q) = %d, %v", value, got, err)
		}
	}
}

func TestCatalogPriceRejectsFractionalRubles(t *testing.T) {
	if _, err := catalogPrice(json.Number("1200.50")); err == nil {
		t.Fatal("fractional rubles were accepted")
	}
}

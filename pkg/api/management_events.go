package api

import (
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
)

var managementUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type AccountRegisteredEvent struct {
	AccountID string `json:"account_id"`
	Email     string `json:"email"`
	Name      string `json:"name,omitempty"`
	Surname   string `json:"surname,omitempty"`
}

func (e AccountRegisteredEvent) Validate() error {
	if _, err := parseAccountEmail(e.Email); err != nil {
		return err
	}
	if !managementUUIDPattern.MatchString(e.AccountID) {
		return errors.New("invalid account_id")
	}
	if strings.TrimSpace(e.Name) == "" {
		return errors.New("name is required")
	}
	return nil
}

type PaymentSuccessEventV2 struct {
	PaymentSuccessEvent
	AccountID string   `json:"account_id,omitempty"`
	Category  string   `json:"category,omitempty"`
	CourseIDs []string `json:"course_ids,omitempty"`
}

func (e PaymentSuccessEventV2) Validate() error {
	if !ValidTransactionID(e.TransactionID) {
		return errors.New("invalid transaction_id")
	}
	if _, err := parseAccountEmail(e.CustomerEmail); err != nil {
		return err
	}
	if e.Status != "SUCCESS" {
		return fmt.Errorf("invalid status %q", e.Status)
	}
	if e.AccountID != "" {
		if !managementUUIDPattern.MatchString(e.AccountID) {
			return errors.New("invalid account_id")
		}
	}
	if e.Category == "" {
		return errors.New("category is required")
	}
	return nil
}

func parseAccountEmail(value string) (string, error) {
	value = strings.TrimSpace(value)
	address, err := mail.ParseAddress(value)
	if err != nil || address.Address != value || strings.ContainsAny(value, "\r\n") {
		return "", errors.New("invalid email")
	}
	return value, nil
}

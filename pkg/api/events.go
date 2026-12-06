package api

import (
	"errors"
	"regexp"
)

const MoodleProvisionSuccessSubject = "provisioning.moodle.success"

type PaymentSuccessEvent struct {
	ServiceTitle    string   `json:"service_title,omitempty"`
	Amount          string   `json:"amount,omitempty"`
	TransactionID   string   `json:"transaction_id"`
	PaymentID       string   `json:"payment_id"`
	ServiceID       int      `json:"service_id"`
	AccountID       string   `json:"account_id,omitempty"`
	Category        string   `json:"category,omitempty"`
	CourseIDs       []string `json:"course_ids,omitempty"`
	CustomerEmail   string   `json:"customer_email"`
	CustomerName    string   `json:"customer_name"`
	CustomerSurname string   `json:"customer_surname"`
	Status          string   `json:"status"`
}

type MoodleProvisionSuccessEvent struct {
	TransactionID string   `json:"transaction_id"`
	CustomerEmail string   `json:"customer_email"`
	CustomerName  string   `json:"customer_name"`
	CourseNames   []string `json:"course_names"`
}

func (e MoodleProvisionSuccessEvent) Validate() error {
	if !ValidTransactionID(e.TransactionID) || len(e.CourseNames) == 0 {
		return errors.New("invalid Moodle access event")
	}
	address, err := parseAccountEmail(e.CustomerEmail)
	if err != nil || address != e.CustomerEmail {
		return errors.New("invalid Moodle access recipient")
	}
	return nil
}

var transactionIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func ValidTransactionID(id string) bool { return transactionIDPattern.MatchString(id) }

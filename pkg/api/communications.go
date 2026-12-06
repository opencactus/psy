package api

import "time"

type EmailEvent struct {
	ID        string     `json:"id"`
	Email     string     `json:"email"`
	Subject   string     `json:"subject"`
	Text      string     `json:"text"`
	URL       string     `json:"url"`
	Button    string     `json:"button"`
	NoticeID  string     `json:"notice_id,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}
type RefundEvent struct {
	TransactionID string `json:"transaction_id"`
	RefundID      string `json:"refund_id"`
}
type PurchaseRecord struct {
	PaymentSuccessEvent
	RefundStatus string `json:"refund_status"`
}

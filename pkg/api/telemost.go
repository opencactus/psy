package api

import "errors"

const GroupChatInviteSubject = "provisioning.telemost.invite"

func GroupChatPath(groupID string) string {
	return "/office/groups/" + groupID + "/chat"
}

type TelemostChatJob struct {
	GroupID   string `json:"group_id"`
	AttemptID string `json:"attempt_id"`
	GroupName string `json:"group_name"`
	ChatID    string `json:"chat_id,omitempty"`
}

type TelemostChatResult struct {
	AttemptID  string `json:"attempt_id"`
	Status     string `json:"status"`
	ChatID     string `json:"chat_id,omitempty"`
	InviteHash string `json:"invite_hash,omitempty"`
}

type GroupChatInviteEvent struct {
	GroupID       string `json:"group_id"`
	AccountID     string `json:"account_id"`
	GroupName     string `json:"group_name"`
	CustomerEmail string `json:"customer_email"`
	CustomerName  string `json:"customer_name"`
}

func (e GroupChatInviteEvent) Validate() error {
	if !ValidTransactionID(e.GroupID) || !ValidTransactionID(e.AccountID) || e.GroupName == "" {
		return errors.New("invalid group invitation")
	}
	email, err := parseAccountEmail(e.CustomerEmail)
	if err != nil || email != e.CustomerEmail {
		return errors.New("invalid invite recipient")
	}
	return nil
}

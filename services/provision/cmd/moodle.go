package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"psy/pkg/api"
)

type MoodleUser struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
	Binding  string `json:"idnumber"`
}

type reservedMoodleAccount struct {
	Username     string                 `json:"username"`
	Password     string                 `json:"password"`
	Email        string                 `json:"email"`
	Binding      string                 `json:"binding"`
	Name         string                 `json:"name"`
	Surname      string                 `json:"surname"`
	MoodleUserID int                    `json:"moodle_user_id"`
	Retired      []retiredMoodleAccount `json:"retired"`
}

type retiredMoodleAccount struct {
	Binding  string `json:"binding"`
	Username string `json:"username"`
	UserID   int    `json:"moodle_user_id"`
}

func (app *ProvisionApp) prepareMoodleAccount(ctx context.Context, event api.PaymentSuccessEvent, moodleUserID int, ready bool) (reservedMoodleAccount, error) {
	var account reservedMoodleAccount
	payload, err := json.Marshal(struct {
		AccountID    string `json:"account_id"`
		MoodleUserID int    `json:"moodle_user_id"`
		Ready        bool   `json:"ready"`
	}{AccountID: event.AccountID, MoodleUserID: moodleUserID, Ready: ready})
	if err != nil {
		return account, err
	}
	endpoint := strings.TrimRight(app.ManagementURL, "/") + "/internal/moodle/orders/" + event.TransactionID + "/account"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return account, err
	}
	request.Header.Set("Authorization", "Bearer "+app.ManagementToken)
	request.Header.Set("Content-Type", "application/json")
	response, err := app.HTTPClient.Do(request)
	if err != nil {
		return account, errors.New("could not reach Moodle credential service")
	}
	defer response.Body.Close()
	if moodleUserID != 0 && response.StatusCode == http.StatusNoContent {
		return account, nil
	}
	if response.StatusCode != http.StatusOK || moodleUserID != 0 {
		return account, fmt.Errorf("Moodle credential service returned HTTP %d", response.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&account)
	if err != nil || account.Username == "" || account.Email == "" || account.MoodleUserID < 0 ||
		(account.MoodleUserID == 0 && (account.Password == "" || account.Binding == "")) {
		return account, errors.New("invalid reserved Moodle credentials")
	}
	return account, nil
}

func (app *ProvisionApp) ensureMoodleUser(ctx context.Context, account reservedMoodleAccount) (MoodleUser, error) {
	// Use a private marker to recover a lost create response. An email was
	// supplied by the platform account holder and cannot prove ownership.
	user, err := app.getMoodleUserByBinding(ctx, account.Binding, account.Username)
	if err != nil || user.ID > 0 {
		return user, err
	}
	for _, retired := range account.Retired {
		if retired.Binding == "" || retired.Binding == account.Binding || retired.Username == "" {
			return MoodleUser{}, errors.New("invalid deleted Moodle account binding")
		}
		if err := app.releaseRetiredMoodleAccount(ctx, retired); err != nil {
			return MoodleUser{}, err
		}
	}
	return app.createMoodleUser(ctx, account)
}

// Allow re-registration only after releasing a profile whose private binding
// was recorded during deletion. Never adopt a Moodle profile by email.
func (app *ProvisionApp) releaseRetiredMoodleAccount(ctx context.Context, retired retiredMoodleAccount) error {
	user, err := app.getMoodleUserByBinding(ctx, retired.Binding, retired.Username)
	if err != nil || user.ID == 0 {
		return err
	}
	if retired.UserID != 0 && user.ID != retired.UserID {
		return errors.New("Moodle deleted account binding conflict")
	}
	key := sha256.Sum256([]byte(retired.Binding))
	email := fmt.Sprintf("retired-%x@example.invalid", key[:16])
	body, err := app.callMoodleAPI(ctx, url.Values{
		"wsfunction": {"core_user_update_users"}, "users[0][id]": {strconv.Itoa(user.ID)},
		"users[0][email]": {email}, "users[0][suspended]": {"1"},
	})
	if err != nil {
		return err
	}
	var result struct {
		Warnings []json.RawMessage `json:"warnings"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.Warnings == nil || len(result.Warnings) != 0 {
		return errors.New("Moodle rejected release of deleted account email")
	}
	return nil
}

func (app *ProvisionApp) getMoodleUserByBinding(ctx context.Context, binding, username string) (MoodleUser, error) {
	params := url.Values{"wsfunction": {"core_user_get_users_by_field"}, "field": {"idnumber"}, "values[0]": {binding}}
	body, err := app.callMoodleAPI(ctx, params)
	if err != nil {
		return MoodleUser{}, err
	}
	var users []MoodleUser
	if err := json.Unmarshal(body, &users); err != nil {
		return MoodleUser{}, errors.New("invalid Moodle user response")
	}
	if len(users) == 0 {
		return MoodleUser{}, nil
	}
	if len(users) != 1 || users[0].ID <= 0 || users[0].Binding != binding ||
		(users[0].Username != "" && users[0].Username != username) {
		return MoodleUser{}, errors.New("ambiguous Moodle user response")
	}
	return users[0], nil
}

func (app *ProvisionApp) createMoodleUser(ctx context.Context, account reservedMoodleAccount) (MoodleUser, error) {
	firstName, lastName := strings.TrimSpace(account.Name), strings.TrimSpace(account.Surname)
	if firstName == "" {
		firstName = "Участник"
	}
	if lastName == "" {
		lastName = "Платформы"
	}
	params := url.Values{
		"wsfunction": {"core_user_create_users"}, "users[0][username]": {account.Username}, "users[0][password]": {account.Password},
		"users[0][email]": {account.Email}, "users[0][firstname]": {firstName}, "users[0][lastname]": {lastName},
		"users[0][idnumber]": {account.Binding}, "users[0][auth]": {"manual"}, "users[0][maildisplay]": {"0"},
	}
	body, err := app.callMoodleAPI(ctx, params)
	if err != nil {
		return MoodleUser{}, err
	}
	var users []MoodleUser
	if err := json.Unmarshal(body, &users); err != nil || len(users) != 1 || users[0].ID <= 0 || users[0].Username != account.Username {
		return MoodleUser{}, errors.New("invalid Moodle create-user response")
	}
	return users[0], nil
}

func (app *ProvisionApp) enrolMoodleUser(ctx context.Context, userID, courseID int) error {
	body, err := app.callMoodleAPI(ctx, url.Values{
		"wsfunction": {"enrol_manual_enrol_users"}, "enrolments[0][roleid]": {"5"},
		"enrolments[0][userid]": {strconv.Itoa(userID)}, "enrolments[0][courseid]": {strconv.Itoa(courseID)},
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) != "null" {
		return errors.New("invalid Moodle enrolment response")
	}
	return nil
}

func (app *ProvisionApp) callMoodleAPI(ctx context.Context, params url.Values) ([]byte, error) {
	params.Set("wstoken", app.MoodleToken)
	params.Set("moodlewsrestformat", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, app.MoodleURL+"/webservice/rest/server.php", strings.NewReader(params.Encode()))
	if err != nil {
		return nil, err
	}
	public, err := url.Parse(app.MoodlePublicURL)
	if err != nil {
		return nil, errors.New("invalid Moodle public URL")
	}
	req.Host = public.Host
	req.Header.Set("X-Forwarded-Proto", public.Scheme)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Moodle request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Moodle returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, api.MaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > api.MaxResponseBytes {
		return nil, errors.New("Moodle response exceeds size limit")
	}
	var failure struct {
		Exception string `json:"exception"`
	}
	if json.Unmarshal(body, &failure) == nil && failure.Exception != "" {
		// Moodle errors may echo submitted fields. Do not return their message or body.
		return nil, fmt.Errorf("Moodle API rejected %s", params.Get("wsfunction"))
	}
	return body, nil
}

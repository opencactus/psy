package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
)

const telemostRPCURL = "https://yandex.ru/messenger/api/registry/api/"

var (
	errTelemostRejected = errors.New("Telemost rejected the operation")
	errTelemostVersion  = errors.New("Telemost chat version changed")
)

type telemostClient struct {
	HTTP     *http.Client
	Endpoint string
	Token    string
}

type telemostChat struct {
	ID         string `json:"chat_id"`
	Version    int64  `json:"version"`
	InviteHash string `json:"invite_hash"`
	Public     bool   `json:"public"`
}

func (c telemostClient) create(ctx context.Context, name string) (telemostChat, error) {
	var data struct {
		Chat   telemostChat      `json:"chat"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := c.call(ctx, "create_chat", map[string]any{
		"name": name, "description": "", "permissions": map[string]any{"users": []string{}},
		"group_refs": []string{}, "department_refs": []string{}, "channel": false, "is_public": true,
	}, &data); err != nil {
		return telemostChat{}, err
	}
	if data.Chat.ID == "" || data.Chat.Version <= 0 || len(data.Errors) != 0 {
		return telemostChat{}, errors.New("invalid Telemost create_chat response")
	}
	return data.Chat, nil
}

func (c telemostClient) currentChat(ctx context.Context, chatID string) (telemostChat, error) {
	var data struct {
		telemostChat
		Chats []telemostChat `json:"chats"`
	}
	if err := c.call(ctx, "get_chats_info", map[string]string{"chat_id": chatID}, &data); err != nil {
		return telemostChat{}, err
	}
	chat := data.telemostChat
	if len(data.Chats) == 1 {
		chat = data.Chats[0]
	}
	if chat.ID != chatID || chat.Version <= 0 {
		return telemostChat{}, errors.New("invalid Telemost chat info")
	}
	return chat, nil
}

func (c telemostClient) enableLink(ctx context.Context, chatID string) (telemostChat, error) {
	for range 3 {
		chat, err := c.currentChat(ctx, chatID)
		if err != nil {
			return telemostChat{}, err
		}
		if chat.Public && api.ValidTransactionID(chat.InviteHash) {
			return chat, nil
		}
		var updated telemostChat
		err = c.call(ctx, "set_chat_info", map[string]any{
			"chat_id": chatID, "version": chat.Version, "public": true,
		}, &updated)
		if errors.Is(err, errTelemostVersion) {
			continue
		}
		if err != nil {
			return telemostChat{}, err
		}
		if updated.ID != chatID || !updated.Public || !api.ValidTransactionID(updated.InviteHash) {
			return telemostChat{}, errors.New("invalid Telemost public link response")
		}
		return updated, nil
	}
	return telemostChat{}, errTelemostVersion
}

func (c telemostClient) call(ctx context.Context, method string, params any, out any) error {
	data, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("request", string(data)); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "OAuth "+c.Token)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-Application-Id", "Yamb-web")
	req.Header.Set("X-Version", "5")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("Telemost %s connection failed", method)
	}
	defer resp.Body.Close()
	var envelope struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&envelope)
	if resp.StatusCode == http.StatusConflict || envelope.Status == "error" {
		var failure struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(envelope.Data, &failure)
		if resp.StatusCode == http.StatusConflict || failure.Code == "chat_version_is_mismatch" {
			return fmt.Errorf("%w: %s", errTelemostVersion, method)
		}
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout {
		return fmt.Errorf("%w: %s HTTP %d", errTelemostRejected, method, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Telemost %s returned HTTP %d", method, resp.StatusCode)
	}
	if decodeErr != nil {
		return fmt.Errorf("invalid Telemost %s response", method)
	}
	if envelope.Status == "error" {
		return fmt.Errorf("%w: %s", errTelemostRejected, method)
	}
	if envelope.Status != "ok" || json.Unmarshal(envelope.Data, out) != nil {
		return fmt.Errorf("invalid Telemost %s data", method)
	}
	return nil
}

func (app *ProvisionApp) runTelemost(ctx context.Context, client telemostClient) error {
	for ctx.Err() == nil {
		hasJob, err := app.processTelemostJob(ctx, client)
		if err != nil && ctx.Err() == nil {
			slog.Warn("process Telemost chat", "error", err)
		}
		hasInvite, err := app.publishChatInvite(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("publish group invitation", "error", err)
		}
		if hasJob || hasInvite {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

func (app *ProvisionApp) processTelemostJob(ctx context.Context, client telemostClient) (bool, error) {
	var job api.TelemostChatJob
	ok, err := app.telemostRequest(ctx, http.MethodPost, "chats/claim", nil, &job)
	if err != nil || !ok {
		return false, err
	}
	if !api.ValidTransactionID(job.GroupID) || !api.ValidTransactionID(job.AttemptID) {
		return false, errors.New("invalid Telemost chat job")
	}

	// Finish an operation already sent to Telemost even if the worker shuts down.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 35*time.Second)
	defer cancel()
	var chat telemostChat
	var rpcErr error
	status := "created"
	if job.ChatID == "" {
		chat, rpcErr = client.create(ctx, job.GroupName)
	} else {
		status = "ready"
		chat, rpcErr = client.enableLink(ctx, job.ChatID)
	}
	if rpcErr != nil {
		status = "failed"
		if job.ChatID == "" && !errors.Is(rpcErr, errTelemostRejected) {
			status = "uncertain"
		}
	}
	result := api.TelemostChatResult{
		AttemptID: job.AttemptID, Status: status, ChatID: chat.ID, InviteHash: chat.InviteHash,
	}
	for {
		_, err = app.telemostRequest(ctx, http.MethodPut, "chats/"+job.GroupID, result, nil)
		if err == nil {
			return true, rpcErr
		}
		var status *api.HTTPError
		if errors.As(err, &status) && status.StatusCode < 500 {
			return false, err
		}
		select {
		case <-ctx.Done():
			return false, err
		case <-time.After(time.Second):
		}
	}
}

func (app *ProvisionApp) publishChatInvite(ctx context.Context) (bool, error) {
	var event api.GroupChatInviteEvent
	ok, err := app.telemostRequest(ctx, http.MethodGet, "invites/next", nil, &event)
	if err != nil || !ok {
		return false, err
	}
	if err := event.Validate(); err != nil {
		return false, err
	}
	data, err := json.Marshal(event)
	if err != nil {
		return false, err
	}
	if _, err := app.Publisher.Publish(ctx, api.GroupChatInviteSubject, data,
		jetstream.WithMsgID("telemost-invite:"+event.GroupID+":"+event.AccountID)); err != nil {
		return false, err
	}
	_, err = app.telemostRequest(ctx, http.MethodDelete, "invites/"+event.GroupID+"/"+event.AccountID, nil, nil)
	return err == nil, err
}

func (app *ProvisionApp) telemostRequest(ctx context.Context, method, path string, input, result any) (bool, error) {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return false, err
		}
		body = bytes.NewReader(data)
	}
	endpoint := strings.TrimRight(app.ManagementURL, "/") + "/internal/telemost/" + path
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+app.ManagementToken)
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.HTTPClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if result != nil && resp.StatusCode == http.StatusOK {
		return true, json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(result)
	}
	if resp.StatusCode == http.StatusNoContent {
		return false, nil
	}
	return false, &api.HTTPError{StatusCode: resp.StatusCode}
}

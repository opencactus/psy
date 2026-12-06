package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"psy/pkg/api"
)

type registrationEmail struct {
	ID    string
	Email string
	Name  string
	Code  string
}

func (app *NotificationApp) emailBrand(ctx context.Context) (string, error) {
	brand, err := api.FetchJSON[struct{ Name string }](ctx, app.ManagementClient, app.ManagementURL+"/internal/email/brand", app.ManagementToken)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(brand.Name) == "" {
		return "", fmt.Errorf("organization name is empty")
	}
	return brand.Name, nil
}

func runMailQueue(ctx context.Context, queue string, deliver func(context.Context) (bool, error)) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		delivered, err := deliver(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			slog.Warn("email queue retry", "queue", queue, "error", err)
		}
		if delivered {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (app *NotificationApp) deliverRegistrationEmail(ctx context.Context) (bool, error) {
	response, err := app.mailQueueRequest(ctx, "registration", "/claim")
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNoContent {
		return false, nil
	}
	var job registrationEmail
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&job) != nil ||
		uuid.Validate(job.ID) != nil || len(job.Code) != 8 || strings.ContainsAny(job.Email, "\r\n") || job.Email == "" {
		return false, fmt.Errorf("invalid registration email queue response (HTTP %d)", response.StatusCode)
	}
	err = app.deliverEmail(ctx, "registration."+job.ID, job.Email, func(brand string) ([]byte, error) {
		return app.buildAccessEmail(job.Email, "Подтвердите адрес почты", job.ID, accessEmail{
			Title: "Подтвердите адрес почты", Brand: brand, SiteURL: app.SiteURL, CustomerName: job.Name, Code: job.Code,
		})
	})
	if err != nil {
		return false, err
	}
	ack, err := app.mailQueueRequest(ctx, "registration", "/"+job.ID+"/sent")
	if err != nil {
		return false, err
	}
	defer ack.Body.Close()
	if ack.StatusCode != http.StatusNoContent {
		return false, fmt.Errorf("acknowledge registration email: HTTP %d", ack.StatusCode)
	}
	return true, nil
}

func (app *NotificationApp) mailQueueRequest(ctx context.Context, queue, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, app.ManagementURL+"/internal/"+queue+"/email"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+app.ManagementToken)
	return app.ManagementClient.Do(req)
}

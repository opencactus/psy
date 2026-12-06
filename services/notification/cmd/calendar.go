package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"psy/pkg/api"
)

func (app *NotificationApp) deliverCalendarEmail(ctx context.Context) (bool, error) {
	response, err := app.mailQueueRequest(ctx, "calendar", "/claim")
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNoContent {
		return false, nil
	}
	var job api.GroupScheduleEmail
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&job) != nil ||
		uuid.Validate(job.ID) != nil || uuid.Validate(job.Token) != nil || job.CalendarName == "" ||
		job.Email == "" || strings.ContainsAny(job.Email, "\r\n") {
		return false, fmt.Errorf("invalid calendar email queue response (HTTP %d)", response.StatusCode)
	}
	err = app.deliverEmail(ctx, "calendar."+job.ID, job.Email, func(brand string) ([]byte, error) {
		return app.buildAccessEmail(job.Email, "Расписание вашей группы", job.ID, accessEmail{
			Title: "Расписание группы", Brand: brand, SiteURL: app.SiteURL, CustomerName: job.Name, CalendarName: job.CalendarName,
			ActionURL: app.SiteURL + api.GroupSchedulePath(job.Token), ActionLabel: "Открыть расписание",
		})
	})
	if err != nil {
		return false, err
	}
	ack, err := app.mailQueueRequest(ctx, "calendar", "/"+job.ID+"/sent")
	if err != nil {
		return false, err
	}
	defer ack.Body.Close()
	if ack.StatusCode != http.StatusNoContent {
		return false, fmt.Errorf("acknowledge calendar email: HTTP %d", ack.StatusCode)
	}
	return true, nil
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"golang.org/x/sync/errgroup"

	"psy/pkg/api"
	"psy/pkg/api/broker"
)

type ManagementCourse struct {
	ID             int    `json:"id"`
	Name           string `json:"name"`
	MoodleCourseID int    `json:"moodle_course_id"`
}

type ManagementServiceResponse struct {
	ID     int `json:"id"`
	Access []struct {
		Course ManagementCourse `json:"courses_id"`
	} `json:"access"`
}

type ProvisionApp struct {
	ManagementURL   string
	ManagementToken string
	MoodleURL       string
	MoodlePublicURL string
	MoodleToken     string
	Receipts        jetstream.KeyValue
	Publisher       jetstream.Publisher
	HTTPClient      *http.Client
	MediaStore      jetstream.KeyValue
	Media           yandexDiskMedia
}

func main() {
	api.SetupLogger("provision")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("service failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if err := api.RequireEnv("MANAGEMENT_INTERNAL_URL", "MOODLE_INTERNAL_URL", "MOODLE_URL", "MOODLE_TOKEN"); err != nil {
		return err
	}
	demo := strings.EqualFold(api.Env("DEMO_AUTH", "false"), "true") || api.Env("DEMO_AUTH", "") == "1"
	if !demo && os.Getenv("MANAGEMENT_INTERNAL_TOKEN") == "" {
		return errors.New("MANAGEMENT_INTERNAL_TOKEN is required when DEMO_AUTH is false")
	}
	for _, key := range []string{"MOODLE_INTERNAL_URL", "MOODLE_URL"} {
		value, err := url.Parse(os.Getenv(key))
		if err != nil || value.Host == "" || (value.Scheme != "http" && value.Scheme != "https") {
			return fmt.Errorf("invalid %s", key)
		}
	}
	nc, js, err := broker.Connect(ctx, "provision")
	if err != nil {
		return err
	}
	defer nc.Close()
	receipts, err := broker.OpenReceipts(ctx, js, "PROVISION_RECEIPTS")
	if err != nil {
		return err
	}
	httpClient := &http.Client{Timeout: 10 * time.Second}
	mediaHTTPClient := &http.Client{Timeout: 30 * time.Minute}
	app := &ProvisionApp{
		ManagementURL: os.Getenv("MANAGEMENT_INTERNAL_URL"), ManagementToken: os.Getenv("MANAGEMENT_INTERNAL_TOKEN"),
		MoodleURL: strings.TrimRight(os.Getenv("MOODLE_INTERNAL_URL"), "/"), MoodlePublicURL: os.Getenv("MOODLE_URL"), MoodleToken: os.Getenv("MOODLE_TOKEN"),
		Receipts: receipts, Publisher: js, HTTPClient: httpClient,
	}
	mediaStore, err := broker.OpenReceipts(ctx, js, "PROVISION_MEDIA")
	if err != nil {
		return err
	}
	app.MediaStore = mediaStore
	app.Media = yandexDiskMedia{HTTP: mediaHTTPClient, Config: mediaConfig{
		DiskURL: strings.TrimRight(os.Getenv("YANDEX_DISK_API_URL"), "/"), DiskToken: os.Getenv("YANDEX_DISK_TOKEN"),
		DiskBasePath: api.Env("YANDEX_DISK_BASE_PATH", "psy-media"), InternalToken: os.Getenv("PROVISION_MEDIA_TOKEN"),
	}}
	group, work := errgroup.WithContext(ctx)
	group.Go(func() error {
		return broker.ConsumeIndependent(work, js, "BILLING", "provision-service", "billing.payment.success", app.handlePaymentSuccess)
	})
	group.Go(func() error { return app.serveMedia(work) })
	if token := strings.TrimSpace(os.Getenv("TELEMOST_TOKEN")); token != "" {
		if app.ManagementToken == "" {
			return errors.New("MANAGEMENT_INTERNAL_TOKEN is required for Telemost")
		}
		client := telemostClient{
			Endpoint: telemostRPCURL, Token: token,
			HTTP: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}},
		}
		group.Go(func() error { return app.runTelemost(work, client) })
	}
	return group.Wait()
}

func (app *ProvisionApp) handlePaymentSuccess(ctx context.Context, data []byte) error {
	var event api.PaymentSuccessEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return broker.ErrInvalidEvent
	}
	accountID, err := uuid.Parse(event.AccountID)
	if !api.ValidTransactionID(event.TransactionID) || event.Status != "SUCCESS" || event.ServiceID <= 0 || err != nil || accountID == uuid.Nil {
		return broker.ErrInvalidEvent
	}
	event.AccountID = accountID.String()
	log := slog.Default().With("transaction_id", event.TransactionID)
	key := "order." + event.TransactionID
	entry, err := app.Receipts.Get(ctx, key)
	if err == nil {
		var receipt struct {
			Done bool `json:"done"`
		}
		if err := json.Unmarshal(entry.Value(), &receipt); err != nil {
			return errors.New("invalid stored provisioning receipt")
		}
		if receipt.Done {
			log.Info("event already processed")
			return nil
		}
	} else if !errors.Is(err, jetstream.ErrKeyNotFound) {
		return err
	}
	if err := app.provision(ctx, event); err != nil {
		return fmt.Errorf("provision order %s: %w", event.TransactionID, err)
	}
	if _, err := app.Receipts.Put(ctx, key, []byte(`{"done":true}`)); err != nil {
		return err
	}
	log.Info("access provisioning completed")
	return nil
}

func (app *ProvisionApp) provision(ctx context.Context, event api.PaymentSuccessEvent) error {
	endpoint := fmt.Sprintf("%s/items/services/%d?fields=*,access.courses_id.*", app.ManagementURL, event.ServiceID)
	service, err := api.FetchJSON[ManagementServiceResponse](ctx, app.HTTPClient, endpoint, app.ManagementToken)
	if err != nil {
		return err
	}
	if service.ID != event.ServiceID {
		return errors.New("service response does not match payment")
	}
	var courses []ManagementCourse
	for _, access := range service.Access {
		if access.Course.MoodleCourseID > 1 {
			courses = append(courses, access.Course)
		}
	}
	if len(courses) == 0 {
		return nil
	}
	account, err := app.prepareMoodleAccount(ctx, event, 0, false)
	if err != nil {
		return err
	}
	userID := account.MoodleUserID
	if userID == 0 {
		user, err := app.ensureMoodleUser(ctx, account)
		if err != nil {
			return err
		}
		userID = user.ID
		if _, err := app.prepareMoodleAccount(ctx, event, userID, false); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(courses))
	for _, course := range courses {
		if err := app.enrolMoodleUser(ctx, userID, course.MoodleCourseID); err != nil {
			return fmt.Errorf("enrol course %d: %w", course.MoodleCourseID, err)
		}
		names = append(names, course.Name)
	}
	if _, err := app.prepareMoodleAccount(ctx, event, userID, true); err != nil {
		return err
	}
	notice := api.MoodleProvisionSuccessEvent{
		TransactionID: event.TransactionID, CustomerEmail: account.Email, CustomerName: account.Name, CourseNames: names,
	}
	if err := notice.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(notice)
	if err != nil {
		return err
	}
	if _, err := app.Publisher.Publish(ctx, api.MoodleProvisionSuccessSubject, payload,
		jetstream.WithMsgID("moodle-access:"+event.TransactionID)); err != nil {
		return fmt.Errorf("publish Moodle access notification: %w", err)
	}
	return nil
}

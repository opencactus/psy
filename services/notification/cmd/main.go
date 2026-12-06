package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
	"psy/pkg/api/broker"
)

type NotificationApp struct {
	Host             string
	Port             string
	User             string
	Pass             string
	From             string
	DemoDir          string
	SiteURL          string
	MoodleURL        string
	Receipts         jetstream.KeyValue
	Template         *template.Template
	Demo             bool
	ManagementURL    string
	ManagementToken  string
	ManagementClient *http.Client
}

func main() {
	api.SetupLogger("notification")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("service failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if err := api.RequireEnv("MANAGEMENT_INTERNAL_TOKEN"); err != nil {
		return err
	}
	demo := strings.EqualFold(api.Env("DEMO_AUTH", "false"), "true") || api.Env("DEMO_AUTH", "") == "1"
	if demo {
		if err := api.RequireEnv("URL", "MOODLE_URL"); err != nil {
			return err
		}
	} else if err := api.RequireEnv("SMTP_HOST", "SMTP_PORT", "SMTP_USER", "SMTP_PASS", "SMTP_FROM", "URL", "MOODLE_URL"); err != nil {
		return err
	}
	from := &mail.Address{Address: "demo@example.com"}
	if !demo {
		parsed, err := mail.ParseAddress(os.Getenv("SMTP_FROM"))
		if err != nil || strings.ContainsAny(os.Getenv("SMTP_FROM"), "\r\n") {
			return errors.New("invalid SMTP_FROM")
		}
		from = parsed
	}
	for _, key := range []string{"URL", "MOODLE_URL"} {
		value, err := url.Parse(os.Getenv(key))
		if err != nil || value.Host == "" || (value.Scheme != "http" && value.Scheme != "https") {
			return fmt.Errorf("invalid %s", key)
		}
	}
	tmpl, err := template.New("email").Parse(emailTemplateHTML)
	if err != nil {
		return fmt.Errorf("parse email template: %w", err)
	}
	nc, js, err := broker.Connect(ctx, "notification")
	if err != nil {
		return err
	}
	defer nc.Close()
	receipts, err := broker.OpenReceipts(ctx, js, "NOTIFICATION_RECEIPTS")
	if err != nil {
		return err
	}
	app := &NotificationApp{
		Host: os.Getenv("SMTP_HOST"), Port: os.Getenv("SMTP_PORT"), User: os.Getenv("SMTP_USER"), Pass: os.Getenv("SMTP_PASS"),
		DemoDir: api.Env("DEMO_EMAIL_DIR", "/var/lib/psy/demo-emails"),
		From:    from.Address, SiteURL: strings.TrimRight(os.Getenv("URL"), "/"),
		MoodleURL: strings.TrimRight(os.Getenv("MOODLE_URL"), "/"), Template: tmpl, Receipts: receipts,
		Demo:             demo,
		ManagementURL:    strings.TrimRight(api.Env("MANAGEMENT_INTERNAL_URL", "http://management:3003"), "/"),
		ManagementToken:  os.Getenv("MANAGEMENT_INTERNAL_TOKEN"),
		ManagementClient: &http.Client{Timeout: 8 * time.Second},
	}
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error { return runMailQueue(groupCtx, "registration", app.deliverRegistrationEmail) })
	group.Go(func() error { return runMailQueue(groupCtx, "calendar", app.deliverCalendarEmail) })
	group.Go(func() error {
		return broker.Consume(groupCtx, js, "PROVISIONING", "notification-service", api.MoodleProvisionSuccessSubject, app.handleProvisionSuccess)
	})
	group.Go(func() error {
		return broker.Consume(groupCtx, js, "PROVISIONING", "notification-telemost", api.GroupChatInviteSubject, app.handleGroupInvite)
	})
	if strings.EqualFold(api.Env("NOTIFICATION_COMMUNICATIONS_ENABLED", "true"), "true") {
		group.Go(func() error {
			return broker.Consume(groupCtx, js, "COMMUNICATIONS", "notification-communications", "communications.email", app.handleEmailEvent)
		})
	}
	return group.Wait()
}

func (app *NotificationApp) handleEmailEvent(ctx context.Context, data []byte) error {
	var event api.EmailEvent
	if err := json.Unmarshal(data, &event); err != nil || event.Email == "" || event.Subject == "" || event.ID == "" || strings.ContainsAny(event.Email, "\r\n") {
		return broker.ErrInvalidEvent
	}
	return app.deliverEmail(ctx, "communication."+event.ID, event.Email, func(brand string) ([]byte, error) {
		return app.buildCommunicationEmail(event, brand)
	})
}

func (app *NotificationApp) handleProvisionSuccess(ctx context.Context, data []byte) error {
	var event api.MoodleProvisionSuccessEvent
	if err := json.Unmarshal(data, &event); err != nil || event.Validate() != nil {
		return broker.ErrInvalidEvent
	}
	return app.deliverEmail(ctx, "order."+event.TransactionID, event.CustomerEmail, func(brand string) ([]byte, error) {
		return app.buildEmail(event, brand)
	})
}

func (app *NotificationApp) handleGroupInvite(ctx context.Context, data []byte) error {
	var event api.GroupChatInviteEvent
	if err := json.Unmarshal(data, &event); err != nil || event.Validate() != nil {
		return broker.ErrInvalidEvent
	}
	return app.deliverEmail(ctx, "telemost."+event.GroupID+"."+event.AccountID, event.CustomerEmail, func(brand string) ([]byte, error) {
		return app.buildGroupInviteEmail(event, brand)
	})
}

func (app *NotificationApp) deliverEmail(ctx context.Context, key, recipient string, build func(brand string) ([]byte, error)) error {
	if _, err := app.Receipts.Get(ctx, key); err == nil {
		return nil
	} else if !errors.Is(err, jetstream.ErrKeyNotFound) {
		return err
	}
	brand, err := app.emailBrand(ctx)
	if err != nil {
		return err
	}
	message, err := build(brand)
	if err != nil {
		return err
	}
	if err := app.sendEmail(ctx, recipient, message); err != nil {
		return fmt.Errorf("send email %s: %w", key, err)
	}
	if _, err := app.Receipts.Put(ctx, key, []byte("sent")); err != nil {
		return err
	}
	slog.Info("email delivered", "message_id", key)
	return nil
}

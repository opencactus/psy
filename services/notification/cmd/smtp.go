package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"time"

	"psy/pkg/api"
)

type accessEmail struct {
	Title        string
	Brand        string
	Body         string
	Code         string
	CustomerName string
	CourseNames  []string
	GroupName    string
	CalendarName string
	ActionURL    string
	ActionLabel  string
	MoodleURL    string
	SiteURL      string
}

func (app *NotificationApp) buildEmail(event api.MoodleProvisionSuccessEvent, brand string) ([]byte, error) {
	if err := event.Validate(); err != nil {
		return nil, err
	}
	return app.buildAccessEmail(event.CustomerEmail, "Доступ к обучающей платформе", event.TransactionID, accessEmail{
		Title: "Доступ к курсам открыт", Brand: brand, CustomerName: event.CustomerName, CourseNames: event.CourseNames,
		ActionURL: app.SiteURL + "/office/?tab=moodle", ActionLabel: "Открыть личный кабинет",
		MoodleURL: app.MoodleURL, SiteURL: app.SiteURL,
	})
}

func (app *NotificationApp) buildGroupInviteEmail(event api.GroupChatInviteEvent, brand string) ([]byte, error) {
	if err := event.Validate(); err != nil {
		return nil, err
	}
	return app.buildAccessEmail(event.CustomerEmail, "Приглашение в чат группы", event.GroupID+"."+event.AccountID, accessEmail{
		Title: "Приглашение в чат группы", Brand: brand, CustomerName: event.CustomerName, GroupName: event.GroupName,
		ActionURL: app.SiteURL + api.GroupChatPath(event.GroupID), ActionLabel: "Присоединиться к чату", SiteURL: app.SiteURL,
	})
}

func (app *NotificationApp) buildAccessEmail(to, subject, id string, view accessEmail) ([]byte, error) {
	var body bytes.Buffer
	if err := app.Template.Execute(&body, view); err != nil {
		return nil, fmt.Errorf("render email: %w", err)
	}
	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\nTo: %s\r\nSubject: %s\r\n", (&mail.Address{Name: strings.NewReplacer("\r", " ", "\n", " ").Replace(view.Brand), Address: app.From}).String(), to, mime.QEncoding.Encode("UTF-8", subject))
	fmt.Fprintf(&message, "Message-ID: <%s@%s>\r\nDate: %s\r\n", id, app.Host, time.Now().Format(time.RFC1123Z))
	message.WriteString("MIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	encoder := quotedprintable.NewWriter(&message)
	if _, err := encoder.Write(body.Bytes()); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return message.Bytes(), nil
}

func (app *NotificationApp) buildCommunicationEmail(event api.EmailEvent, brand string) ([]byte, error) {
	if _, err := mail.ParseAddress(event.Email); err != nil {
		return nil, err
	}
	return app.buildAccessEmail(event.Email, event.Subject, event.ID, accessEmail{
		Title: event.Subject, Brand: brand, Body: event.Text, SiteURL: app.SiteURL, ActionURL: event.URL, ActionLabel: event.Button,
	})
}

func (app *NotificationApp) sendEmail(ctx context.Context, to string, message []byte) error {
	if app.Demo {
		directory := app.DemoDir
		if directory == "" {
			directory = filepath.Join(os.TempDir(), "psy-demo-emails")
		}
		if err := os.MkdirAll(directory, 0o750); err != nil {
			return fmt.Errorf("create demo email directory: %w", err)
		}
		file, err := os.CreateTemp(directory, "email-*.eml")
		if err != nil {
			return fmt.Errorf("create demo email: %w", err)
		}
		name := file.Name()
		defer func() {
			if err != nil {
				_ = os.Remove(name)
			}
		}()
		if err = file.Chmod(0o600); err == nil {
			_, err = file.Write(message)
		}
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return fmt.Errorf("write demo email: %w", err)
		}
		slog.Info("demo email saved", "recipient", to, "file", name, "bytes", len(message))
		return nil
	}
	if app.Host == "" || app.Port == "" || app.User == "" || app.Pass == "" || app.From == "" {
		return errors.New("SMTP is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	address := net.JoinHostPort(app.Host, app.Port)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	tlsConfig := &tls.Config{ServerName: app.Host, MinVersion: tls.VersionTLS12}
	implicitTLS := app.Port == "465"
	if implicitTLS {
		secure := tls.Client(conn, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			return err
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, app.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if !implicitTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("SMTP server does not support STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if err := client.Auth(smtp.PlainAuth("", app.User, app.Pass, app.Host)); err != nil {
		return err
	}
	if err := client.Mail(app.From); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write(message); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	// DATA's final 250 is the delivery commitment. A failed QUIT must not resend.
	_ = client.Quit()
	return nil
}

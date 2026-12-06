package main

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
)

type testReceipts struct {
	jetstream.KeyValue
	sent   bool
	writes int
}

func (kv *testReceipts) Get(context.Context, string) (jetstream.KeyValueEntry, error) {
	if kv.sent {
		return nil, nil
	}
	return nil, jetstream.ErrKeyNotFound
}
func (kv *testReceipts) Put(context.Context, string, []byte) (uint64, error) {
	kv.writes++
	kv.sent = true
	return 1, nil
}

func notificationEvent() api.MoodleProvisionSuccessEvent {
	return api.MoodleProvisionSuccessEvent{TransactionID: "11111111-1111-4111-8111-111111111111", CustomerEmail: "buyer@example.com", CustomerName: "<script>alert(1)</script>", CourseNames: []string{"Course"}}
}

func TestEmailContainsCabinetLinkAndEscapesContent(t *testing.T) {
	tmpl, err := template.New("email").Parse(emailTemplateHTML)
	if err != nil {
		t.Fatal(err)
	}
	app := &NotificationApp{From: "team@example.com", Host: "smtp.example.com", SiteURL: "https://site.example", MoodleURL: "https://learn.example", Template: tmpl}
	message, err := app.buildEmail(notificationEvent(), "Тестовая организация")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(message))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := mime.ParseMediaType(parsed.Header.Get("Content-Type")); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	if err != nil {
		t.Fatal(err)
	}
	from, err := parsed.Header.AddressList("From")
	if err != nil || len(from) != 1 || from[0].Name != "Тестовая организация" || !strings.Contains(string(body), "Тестовая организация") {
		t.Fatal("configured organization is missing from sender or message")
	}
	if !strings.Contains(string(body), "https://site.example/office/?tab=moodle") || !strings.Contains(string(body), "Course") {
		t.Fatal("cabinet link or course name missing")
	}
	if strings.Contains(string(body), "<script>") || strings.Contains(string(body), "Пароль:") {
		t.Fatal("unsafe content or password in email")
	}
	if parsed.Header.Get("Message-ID") != "<11111111-1111-4111-8111-111111111111@smtp.example.com>" {
		t.Fatal("stable message ID missing")
	}
}

func TestMissingSMTPDoesNotAcknowledgeDelivery(t *testing.T) {
	tmpl := template.Must(template.New("email").Parse(emailTemplateHTML))
	receipts := &testReceipts{}
	brand := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"name":"Организация"}}`)
	}))
	defer brand.Close()
	app := &NotificationApp{Template: tmpl, Receipts: receipts, ManagementURL: brand.URL, ManagementClient: brand.Client()}
	data, _ := json.Marshal(notificationEvent())
	if err := app.handleProvisionSuccess(context.Background(), data); err == nil || !strings.Contains(err.Error(), "SMTP is not configured") {
		t.Fatalf("expected an SMTP configuration error, got %v", err)
	}
	if receipts.writes != 0 {
		t.Fatal("failed email marked as delivered")
	}
	receipts.sent = true
	if err := app.handleProvisionSuccess(context.Background(), data); err != nil {
		t.Fatalf("completed event was sent again: %v", err)
	}
}

func TestDemoEmailIsSavedToConfiguredDirectory(t *testing.T) {
	directory := t.TempDir()
	app := &NotificationApp{Demo: true, DemoDir: directory}
	message := []byte("From: demo@example.com\r\n\r\nhello")
	if err := app.sendEmail(context.Background(), "buyer@example.com", message); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || filepath.Ext(entries[0].Name()) != ".eml" {
		t.Fatalf("saved files: %+v", entries)
	}
	saved, err := os.ReadFile(filepath.Join(directory, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != string(message) {
		t.Fatalf("saved message = %q", saved)
	}
}

func TestEmailRejectsHeaderInjection(t *testing.T) {
	app := &NotificationApp{}
	event := notificationEvent()
	event.CustomerEmail = "buyer@example.com\r\nBcc: attacker@example.com"
	if _, err := app.buildEmail(event, "Тестовая организация"); err == nil {
		t.Fatal("header injection accepted")
	}
	data, _ := json.Marshal(event)
	if err := app.handleProvisionSuccess(context.Background(), data); err == nil {
		t.Fatal("invalid event accepted")
	}
}

func TestGroupInvitationUsesProtectedPlatformLink(t *testing.T) {
	tmpl := template.Must(template.New("email").Parse(emailTemplateHTML))
	app := &NotificationApp{Template: tmpl, SiteURL: "https://site.example"}
	event := api.GroupChatInviteEvent{
		GroupID: "11111111-1111-4111-8111-111111111111", AccountID: "22222222-2222-4222-8222-222222222222",
		GroupName: "1 Группа 23 Поток", CustomerEmail: "buyer@example.com", CustomerName: "<script>",
	}
	message, err := app.buildGroupInviteEmail(event, "Тестовая организация")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(message))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if !strings.Contains(html, "https://site.example"+api.GroupChatPath(event.GroupID)) ||
		!strings.Contains(html, event.GroupName) || strings.Contains(html, "telemost.yandex.ru") ||
		strings.Contains(html, "<script>") {
		t.Fatal("group invitation must use the authorized platform URL and escape user data")
	}
}

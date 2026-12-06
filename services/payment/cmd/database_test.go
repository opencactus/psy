package main

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestDatabaseCommandRejectsResetWithoutConfirmation(t *testing.T) {
	t.Setenv("PAYMENT_DATABASE_URL", "invalid database configuration")
	for _, args := range [][]string{{"reset-orders"}, {"reset-orders", "yes"}} {
		if err := databaseCommand(context.Background(), args); err == nil || !strings.Contains(err.Error(), "--confirm") {
			t.Fatalf("reset must be rejected before connecting to the database: %v", err)
		}
	}
}

func TestMigrationCommandsOnlyNeedDatabaseConfiguration(t *testing.T) {
	db := testDatabase(t)
	config := db.Config().ConnConfig.Copy()
	// Use exactly the isolated schema created by the fixture. No CMS, provider
	// credentials or broker are available to these standalone commands.
	connectionURL := url.URL{
		Scheme: "postgres", User: url.UserPassword(config.User, config.Password),
		Host: net.JoinHostPort(config.Host, strconv.Itoa(int(config.Port))), Path: "/" + config.Database,
	}
	query := url.Values{"sslmode": {"disable"}, "search_path": {config.RuntimeParams["search_path"]}}
	connectionURL.RawQuery = query.Encode()
	t.Setenv("PAYMENT_DATABASE_URL", connectionURL.String())
	t.Setenv("PAYMENT_DB_PASS", "")
	for _, name := range []string{"URL", "MANAGEMENT_INTERNAL_URL", "MANAGEMENT_INTERNAL_TOKEN", "YOOKASSA_SHOP_ID", "YOOKASSA_SECRET_KEY", "NATS_URL"} {
		t.Setenv(name, "")
	}
	ctx := context.Background()
	for _, command := range []string{"migrate-status", "migrate", "migrate-status"} {
		if err := databaseCommand(ctx, []string{command}); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	// URL password must work without an additional PAYMENT_DB_PASS override.
	connection, err := openDatabase(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.Ping(ctx); err != nil {
		t.Fatal(err)
	}
}

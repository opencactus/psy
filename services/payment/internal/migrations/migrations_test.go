package migrations

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	connection := os.Getenv("TEST_DATABASE_URL")
	if connection == "" {
		t.Skip("set TEST_DATABASE_URL to an isolated PostgreSQL database")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(connection)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, err := admin.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		admin.Close()
		if err != nil {
			t.Error(err)
		}
	})
	return db
}

func exec(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, db *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(), `
		SELECT count(*)
		FROM
	`+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHistoricalLedgerMapsToActiveVersions(t *testing.T) {
	for _, test := range []struct {
		length, active int
	}{
		{2, 1}, {3, 2}, {4, 3},
	} {
		applied, ok := historicalApplied(historicalLedger[:test.length])
		if !ok || len(applied) != test.active {
			t.Fatalf("length=%d applied=%v ok=%v", test.length, applied, ok)
		}
	}
	if _, ok := historicalApplied([]ledgerEntry{{1, "bad", "bad"}, {2, "bad", "bad"}}); ok {
		t.Fatal("invalid historical ledger accepted")
	}
}

func TestCurrentLedgerIsReadAsSequentialPrefix(t *testing.T) {
	migrations, err := load(files)
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]ledgerEntry, 0, len(migrations))
	for _, migration := range migrations {
		entries = append(entries, ledgerEntry{Version: migration.Version, Name: migration.Name, Checksum: migration.Checksum})
	}
	applied, historical, err := classifyLedger(entries, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if historical || len(applied) != len(migrations) {
		t.Fatalf("current ledger was not accepted: applied=%v historical=%v", applied, historical)
	}
}

func TestFreshDatabaseAndRepeatedStartup(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	pending, err := Status(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 5 || pending[0].Applied {
		t.Fatal("incorrect initial status")
	}
	var exists bool
	db.QueryRow(ctx, `SELECT to_regclass('payment_schema_migrations') IS NOT NULL`).Scan(&exists)
	if exists {
		t.Fatal("status mutated the database")
	}
	for range 2 {
		if err := Apply(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	states, err := Status(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range states {
		if !state.Applied {
			t.Fatalf("pending migration: %+v", state)
		}
	}
	if count(t, db, "payment_schema_migrations") != 5 {
		t.Fatal("migrations applied more than once")
	}
}

func TestConcurrentMigrators(t *testing.T) {
	db := testDB(t)
	var group sync.WaitGroup
	failures := make(chan error, 2)
	for range 2 {
		group.Add(1)
		go func() { defer group.Done(); failures <- Apply(context.Background(), db) }()
	}
	group.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if count(t, db, "payment_schema_migrations") != 5 {
		t.Fatal("duplicate migration history")
	}
}

func TestFailedMigrationRollsBackDDLAndHistory(t *testing.T) {
	db := testDB(t)
	source := fstest.MapFS{"sql/0001_fail.sql": {Data: []byte("CREATE TABLE partially_applied(id int); SELECT 1/0;")}}
	if err := apply(context.Background(), db, source, false); err == nil {
		t.Fatal("expected failure")
	}
	var exists bool
	if err := db.QueryRow(context.Background(), `SELECT to_regclass('partially_applied') IS NOT NULL
		OR to_regclass('payment_schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("failed migration left partial changes")
	}
}

func TestHistoryMismatchAndSchemaDriftFailBeforeServing(t *testing.T) {
	for _, mode := range []string{"checksum", "future_version", "missing_column", "wrong_type"} {
		t.Run(mode, func(t *testing.T) {
			db := testDB(t)
			if err := Apply(context.Background(), db); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "checksum":
				exec(t, db, `
					UPDATE payment_schema_migrations
					SET checksum = 'changed'
					WHERE version = 1
				`)
			case "future_version":
				exec(t, db, `
					INSERT INTO payment_schema_migrations (version, name, checksum)
					VALUES (999, 'future', 'future')
				`)
			case "missing_column":
				exec(t, db, `ALTER TABLE orders
					DROP COLUMN customer_surname`)
			case "wrong_type":
				exec(t, db, `ALTER TABLE orders
					ALTER COLUMN amount TYPE TEXT`)
			}
			if err := Apply(context.Background(), db); err == nil {
				t.Fatal("incompatible schema/history accepted")
			}
		})
	}
}

func TestExplicitResetDoesNotCascade(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if err := Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `
		INSERT INTO orders (id, service_id, customer_email, customer_name, amount, idempotency_key)
		VALUES ('11111111-1111-4111-8111-111111111111', 1, 'test@example.com', 'Test', 100, '22222222-2222-4222-8222-222222222222')
	`)
	exec(t, db, `
		CREATE TABLE unrelated (
		    id UUID REFERENCES orders(id)
		)
	`)
	if err := ResetOrders(ctx, db); err == nil {
		t.Fatal("reset ignored external dependency")
	}
	if count(t, db, "orders") != 1 {
		t.Fatal("failed reset lost data")
	}
	exec(t, db, `DROP TABLE unrelated`)
	if err := ResetOrders(ctx, db); err != nil {
		t.Fatal(err)
	}
	if count(t, db, "orders") != 0 || count(t, db, "payment_schema_migrations") != 5 {
		t.Fatal("reset did not recreate canonical schema")
	}
}

// Package migrations owns the payment schema. SQL files are immutable once released.
package migrations

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed sql/*.sql
var files embed.FS

const lockID = 73501 // Shared with the previous unversioned migrator.

type migration struct {
	Version             int
	Name, SQL, Checksum string
}

type State struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Applied bool   `json:"applied"`
}

type ledgerEntry struct {
	Version        int
	Name, Checksum string
}

// Databases created by previous releases may already have removed compatibility
// migrations in their ledger. Keep immutable fingerprints in code so those
// databases can finish upgrading without keeping old migrations active for
// new databases.
var historicalLedger = []ledgerEntry{
	{1, "0001_orders.sql", "89ce7d6bd319d91a3598ff26951d13c1f9638571f5cde71337bdbdc072df1eb7"},
	{2, "0002_legacy_orders.sql", "386e98877b5d5aaaf79cc23e306fede7d6a8087da75c913423f2557afe4a45aa"},
	{3, "0003_outbox.sql", "9ef318da0f453561d973ab6e593a2ad5b7ec393d71054aa0e4a31bb78648b378"},
	{4, "0004_refunds.sql", "eff8360b53e71c27858fdbce1e7711ce8b9ba3ab5c441c7896e5a440b17e23d5"},
}

var historicalLedgerAliases = [][]ledgerEntry{
	historicalLedger,
	{
		{1, "0001_orders.sql", "89ce7d6bd319d91a3598ff26951d13c1f9638571f5cde71337bdbdc072df1eb7"},
		{2, "0002_outbox.sql", "9ef318da0f453561d973ab6e593a2ad5b7ec393d71054aa0e4a31bb78648b378"},
		{3, "0003_refunds.sql", "eff8360b53e71c27858fdbce1e7711ce8b9ba3ab5c441c7896e5a440b17e23d5"},
	},
	{
		{1, "0001_orders.sql", "89ce7d6bd319d91a3598ff26951d13c1f9638571f5cde71337bdbdc072df1eb7"},
		{2, "0002_outbox.sql", "8bbad95912956316686c27741160d590de9c9166d9fe3e7de535d2e81a3b1cb4"},
		{3, "0003_refunds.sql", "13cee7dcc7c67dbe454d4892c901caf7d11ce335a4eb661abe72c1c55ce796fc"},
	},
}

var errOrphanedLedger = errors.New("orphaned payment migration ledger")

func load(source fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(source, "sql")
	if err != nil {
		return nil, err
	}
	var result []migration
	for _, entry := range entries {
		version, name, ok := strings.Cut(entry.Name(), "_")
		n, err := strconv.Atoi(version)
		if entry.IsDir() || !ok || err != nil || n != len(result)+1 || !strings.HasSuffix(name, ".sql") {
			return nil, fmt.Errorf("invalid migration filename %q", entry.Name())
		}
		sql, err := fs.ReadFile(source, "sql/"+entry.Name())
		if err != nil {
			return nil, err
		}
		result = append(result, migration{n, entry.Name(), string(sql), fmt.Sprintf("%x", sha256.Sum256(sql))})
	}
	if len(result) == 0 {
		return nil, errors.New("no payment migrations found")
	}
	return result, nil
}

func Apply(ctx context.Context, db *pgxpool.Pool) error { return apply(ctx, db, files, false) }

// ResetOrders is intentionally separate from startup. No CASCADE: unknown
// dependencies abort the transaction instead of deleting unrelated tables.
func ResetOrders(ctx context.Context, db *pgxpool.Pool) error { return apply(ctx, db, files, true) }

func apply(ctx context.Context, db *pgxpool.Pool, source fs.FS, reset bool) error {
	migrations, err := load(source)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(lockID)); err != nil {
		return err
	}
	if reset {
		if _, err := tx.Exec(ctx, `
			DROP TABLE IF EXISTS payment_outbox;
			DROP TABLE IF EXISTS orders;
			DROP TYPE IF EXISTS order_status;
			DROP TABLE IF EXISTS payment_schema_migrations;
		`); err != nil {
			return fmt.Errorf("reset payment orders: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS payment_schema_migrations (
		    version INTEGER PRIMARY KEY,
		    name TEXT NOT NULL,
		    checksum TEXT NOT NULL,
		    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		return err
	}
	applied, historical, err := history(ctx, tx, migrations)
	if err != nil {
		if !errors.Is(err, errOrphanedLedger) {
			return err
		}
		// Some early deployments created the ledger after the baseline schema and
		// recorded a later migration as the first row. Re-run the idempotent
		// migrations from the beginning while preserving orders and outbox data.
		if _, err := tx.Exec(ctx, `DELETE FROM payment_schema_migrations`); err != nil {
			return fmt.Errorf("reset orphaned payment migration ledger: %w", err)
		}
		slog.Warn("orphaned payment migration ledger reset; replaying migrations")
		applied = nil
		historical = false
	}
	if historical {
		if err := normalizeHistoricalLedger(ctx, tx, migrations, applied); err != nil {
			return err
		}
	}
	for _, migration := range migrations[len(applied):] {
		if _, err := tx.Exec(ctx, migration.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", migration.Name, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO payment_schema_migrations (version, name, checksum)
			VALUES ($1, $2, $3)
		`, migration.Version, migration.Name, migration.Checksum); err != nil {
			return err
		}
	}
	if err := validate(ctx, tx); err != nil {
		return fmt.Errorf("payment schema is incompatible: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	for _, migration := range migrations[len(applied):] {
		slog.Info("database migration applied", "version", migration.Version, "migration", migration.Name)
	}
	if reset {
		slog.Warn("payment orders reset completed")
	}
	return nil
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func history(ctx context.Context, db querier, migrations []migration) ([]int, bool, error) {
	rows, err := db.Query(ctx, `
		SELECT version, name, checksum
		FROM payment_schema_migrations
		ORDER BY version
	`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var entries []ledgerEntry
	for rows.Next() {
		var entry ledgerEntry
		if err := rows.Scan(&entry.Version, &entry.Name, &entry.Checksum); err != nil {
			return nil, false, err
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return classifyLedger(entries, migrations)
}

func classifyLedger(entries []ledgerEntry, migrations []migration) ([]int, bool, error) {
	if applied, ok := historicalApplied(entries); ok {
		return applied, true, nil
	}
	var applied []int
	for _, entry := range entries {
		if entry.Version != len(applied)+1 || entry.Version > len(migrations) {
			if knownLedgerEntry(entry, migrations) {
				return nil, false, fmt.Errorf("%w: version %d", errOrphanedLedger, entry.Version)
			}
			return nil, false, fmt.Errorf("unsupported payment migration version %d; check image version and migration history", entry.Version)
		}
		expected := migrations[entry.Version-1]
		if entry.Name != expected.Name || entry.Checksum != expected.Checksum {
			return nil, false, fmt.Errorf("payment migration %d checksum/name mismatch; released migrations must not be edited", entry.Version)
		}
		applied = append(applied, entry.Version)
	}
	return applied, false, nil
}

func knownLedgerEntry(entry ledgerEntry, migrations []migration) bool {
	for _, migration := range migrations {
		if entry.Version == migration.Version && entry.Name == migration.Name && entry.Checksum == migration.Checksum {
			return true
		}
	}
	for _, ledger := range historicalLedgerAliases {
		for _, historical := range ledger {
			if entry == historical {
				return true
			}
		}
	}
	return false
}

func normalizeHistoricalLedger(ctx context.Context, tx pgx.Tx, migrations []migration, applied []int) error {
	// A database that completed the retired order-sink migration can already
	// have pending outbox rows with an obsolete target. Move them before the
	// current target constraint is restored; otherwise startup would fail while
	// applying the refunds migration.
	if _, err := tx.Exec(ctx, `
		ALTER TABLE payment_outbox DROP CONSTRAINT IF EXISTS payment_outbox_target_check;
		DELETE FROM payment_outbox legacy
		USING payment_outbox canonical
		WHERE legacy.target NOT IN ('nats', 'management', 'refund')
		  AND canonical.order_id = legacy.order_id
		  AND canonical.target = 'management';
		UPDATE payment_outbox
		SET target = 'management'
		WHERE target NOT IN ('nats', 'management', 'refund');
		ALTER TABLE payment_outbox
			ADD CONSTRAINT payment_outbox_target_check CHECK (target IN ('nats', 'management', 'refund'))
	`); err != nil {
		return fmt.Errorf("normalize historical payment outbox targets: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM payment_schema_migrations
		WHERE version >= 2
	`); err != nil {
		return fmt.Errorf("replace historical payment migration ledger: %w", err)
	}
	for _, migration := range migrations[1:len(applied)] {
		if _, err := tx.Exec(ctx, `
			INSERT INTO payment_schema_migrations (version, name, checksum)
			VALUES ($1, $2, $3)
		`, migration.Version, migration.Name, migration.Checksum); err != nil {
			return fmt.Errorf("record migrated payment schema version %d: %w", migration.Version, err)
		}
	}
	return nil
}

func historicalApplied(entries []ledgerEntry) ([]int, bool) {
	if len(entries) < 2 {
		return nil, false
	}
	for aliasIndex, ledger := range historicalLedgerAliases {
		if len(entries) > len(ledger) {
			continue
		}
		matched := true
		for i, entry := range entries {
			if entry != ledger[i] {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		activeCount := len(entries)
		if aliasIndex == 0 && len(entries) >= 2 {
			// The legacy-orders migration has no equivalent in the active list.
			activeCount--
		}
		applied := make([]int, activeCount)
		for i := range applied {
			applied[i] = i + 1
		}
		return applied, true
	}
	return nil, false
}

func Status(ctx context.Context, db *pgxpool.Pool) ([]State, error) {
	migrations, err := load(files)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background())
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('payment_schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return nil, err
	}
	var applied []int
	if exists {
		applied, _, err = history(ctx, tx, migrations)
		if err != nil {
			return nil, err
		}
	}
	states := make([]State, 0, len(migrations))
	for _, migration := range migrations {
		states = append(states, State{migration.Version, migration.Name, migration.Version <= len(applied)})
	}
	return states, tx.Commit(ctx)
}

// Validate the actual columns on every startup, even when the ledger is current:
// restoring an older dump must fail here, not later in an HTTP checkout.
func validate(ctx context.Context, tx pgx.Tx) error {
	expected := map[string]map[string]string{
		"orders":         {"id": "uuid", "service_id": "int4", "account_id": "uuid", "customer_email": "varchar", "customer_name": "varchar", "customer_surname": "varchar", "customer_phone": "varchar", "amount": "numeric", "status": "order_status", "yookassa_payment_id": "varchar", "idempotency_key": "uuid", "created_at": "timestamptz", "updated_at": "timestamptz", "service_title": "text", "confirmation_url": "text", "return_url": "text"},
		"payment_outbox": {"id": "int8", "order_id": "uuid", "target": "text", "payload": "jsonb", "attempts": "int4", "next_attempt_at": "timestamptz", "delivered_at": "timestamptz", "created_at": "timestamptz"},
	}
	rows, err := tx.Query(ctx, `
		SELECT table_name, column_name, udt_name
		FROM information_schema.columns
		WHERE table_schema = current_schema()
		    AND table_name IN ('orders', 'payment_outbox')
	`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var table, column, actual string
		if err := rows.Scan(&table, &column, &actual); err != nil {
			rows.Close()
			return err
		}
		if wanted, ok := expected[table][column]; ok {
			if actual != wanted {
				rows.Close()
				return fmt.Errorf("%s.%s has type %s, expected %s", table, column, actual, wanted)
			}
			delete(expected[table], column)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	for table, columns := range expected {
		for column := range columns {
			return fmt.Errorf("missing column %s.%s", table, column)
		}
	}

	for table, query := range map[string]string{
		"orders": `
			SELECT id::uuid, service_id::integer, customer_email::text, customer_name::text, customer_surname::text,
			    customer_phone::text, amount::numeric, status::text, yookassa_payment_id::text, idempotency_key::uuid,
			    created_at::timestamptz, updated_at::timestamptz, service_title::text, confirmation_url::text,
			    return_url::text
			FROM orders
			LIMIT 0
		`,
		"payment_outbox": `
			SELECT id::bigint, order_id::uuid, target::text, payload::jsonb, attempts::integer, next_attempt_at::timestamptz,
			    delivered_at::timestamptz, created_at::timestamptz
			FROM payment_outbox
			LIMIT 0
		`,
	} {
		rows, err := tx.Query(ctx, query)
		if err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		rows.Close()
		if rows.Err() != nil {
			return rows.Err()
		}
	}
	var valid bool
	if err := tx.QueryRow(ctx, `
		SELECT count(*) = 4 AND bool_and(e.enumlabel IN ('PENDING', 'SUCCESS', 'CANCELED', 'FAILED'))
		FROM pg_enum e
		JOIN pg_type t ON t.oid = e.enumtypid
		JOIN pg_namespace n ON n.oid = t.typnamespace
		WHERE t.typname = 'order_status'
		    AND n.nspname = current_schema()
	`).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return errors.New("order_status must contain PENDING, SUCCESS, CANCELED and FAILED")
	}
	return nil
}

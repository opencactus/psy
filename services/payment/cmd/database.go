package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"psy/pkg/api"
	"psy/services/payment/internal/migrations"
)

func openDatabase(ctx context.Context) (*pgxpool.Pool, error) {
	if os.Getenv("PAYMENT_DATABASE_URL") == "" {
		if err := api.RequireEnv("PAYMENT_DB_PASS"); err != nil {
			return nil, err
		}
	}
	config, err := pgxpool.ParseConfig(api.Env("PAYMENT_DATABASE_URL", "host=postgres port=5432 user=payment_user dbname=payment_db"))
	if err != nil {
		return nil, errors.New("invalid payment database configuration")
	}
	if password := os.Getenv("PAYMENT_DB_PASS"); password != "" {
		config.ConnConfig.Password = password
	}
	config.ConnConfig.ConnectTimeout = 5 * time.Second
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open payment database: %w", err)
	}
	return db, nil
}

func migrate(ctx context.Context, db *pgxpool.Pool) error { return migrations.Apply(ctx, db) }

func databaseCommand(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("expected migrate, migrate-status or reset-orders --confirm")
	}
	switch args[0] {
	case "migrate", "migrate-status":
		if len(args) != 1 {
			return fmt.Errorf("unexpected arguments for %s", args[0])
		}
	case "reset-orders":
		if len(args) != 2 || args[1] != "--confirm" {
			return errors.New("reset-orders deletes payment orders and outbox; use reset-orders --confirm explicitly")
		}
	default:
		return fmt.Errorf("unknown command %q; use migrate, migrate-status or reset-orders --confirm", args[0])
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	db, err := openDatabase(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	switch args[0] {
	case "migrate":
		return migrate(ctx, db)
	case "reset-orders":
		return migrations.ResetOrders(ctx, db)
	default:
		states, err := migrations.Status(ctx, db)
		if err != nil {
			return err
		}
		for _, state := range states {
			slog.Info("database migration status", "version", state.Version, "migration", state.Name, "applied", state.Applied)
		}
		return nil
	}
}

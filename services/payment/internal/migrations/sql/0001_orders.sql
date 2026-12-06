-- Baseline for a new payment database. Existing tables are adopted by 0002.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
        WHERE t.typname = 'order_status' AND n.nspname = current_schema()
    ) THEN
        CREATE TYPE order_status AS ENUM ('PENDING', 'SUCCESS', 'CANCELED', 'FAILED');
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS orders (
    id UUID PRIMARY KEY,
    service_id INTEGER NOT NULL,
    customer_email VARCHAR(255) NOT NULL,
    customer_name VARCHAR(255) NOT NULL,
    customer_surname VARCHAR(255),
    customer_phone VARCHAR(50),
    amount NUMERIC(10, 2) NOT NULL,
    status order_status NOT NULL DEFAULT 'PENDING',
    yookassa_payment_id VARCHAR(100),
    idempotency_key UUID UNIQUE NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    service_title TEXT NOT NULL DEFAULT '',
    confirmation_url TEXT,
    return_url TEXT NOT NULL DEFAULT ''
);

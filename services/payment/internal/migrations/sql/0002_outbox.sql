CREATE TABLE IF NOT EXISTS payment_outbox (
    id BIGSERIAL PRIMARY KEY,
    order_id UUID NOT NULL REFERENCES orders(id),
    target TEXT NOT NULL CHECK (target IN ('nats', 'management')),
    payload JSONB NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    delivered_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (order_id, target)
);
CREATE INDEX IF NOT EXISTS payment_outbox_pending
    ON payment_outbox (next_attempt_at, id) WHERE delivered_at IS NULL;

CREATE INDEX IF NOT EXISTS orders_account_service_active
    ON orders (account_id, service_id, created_at DESC)
    WHERE status IN ('PENDING', 'SUCCESS') AND refund_status <> 'succeeded';

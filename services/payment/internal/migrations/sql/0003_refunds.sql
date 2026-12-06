ALTER TABLE orders ADD COLUMN IF NOT EXISTS refund_status TEXT NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN IF NOT EXISTS refund_id TEXT NOT NULL DEFAULT '';
ALTER TABLE payment_outbox DROP CONSTRAINT IF EXISTS payment_outbox_target_check;
-- Preserve pending deliveries from the retired order sink while moving them
-- to the replacement service before restoring the canonical constraint.
DELETE FROM payment_outbox legacy
USING payment_outbox canonical
WHERE legacy.target NOT IN ('nats', 'management', 'refund')
  AND canonical.order_id = legacy.order_id
  AND canonical.target = 'management';
UPDATE payment_outbox
SET target = 'management'
WHERE target NOT IN ('nats', 'management', 'refund');
ALTER TABLE payment_outbox ADD CONSTRAINT payment_outbox_target_check CHECK (target IN ('nats', 'management', 'refund'));

-- +goose Up
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS period text NOT NULL DEFAULT 'monthly';
ALTER TABLE shop_subscriptions ADD COLUMN IF NOT EXISTS period text NOT NULL DEFAULT 'monthly';

-- +goose Down
ALTER TABLE shop_subscriptions DROP COLUMN IF EXISTS period;
ALTER TABLE invoices DROP COLUMN IF EXISTS period;

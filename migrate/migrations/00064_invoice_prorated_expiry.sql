-- +goose Up
ALTER TABLE invoices ADD COLUMN prorated_expires_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE invoices DROP COLUMN prorated_expires_at;

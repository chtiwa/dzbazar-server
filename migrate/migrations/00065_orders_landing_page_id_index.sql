-- Experiment checkouts COUNT orders by landing_page_id under a FOR UPDATE experiment lock;
-- deleting a landing page also scans orders. CONCURRENTLY needs no transaction.
-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_orders_landing_page_id ON orders (landing_page_id) WHERE landing_page_id IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS idx_orders_landing_page_id;

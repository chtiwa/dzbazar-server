-- +goose Up
-- Freeze the rest of the delivery address on the order (state since earlier):
-- a repeat order overwrites clients.* and erased the commune of older orders.
ALTER TABLE orders
    ADD COLUMN state_code text NOT NULL DEFAULT '',
    ADD COLUMN city text NOT NULL DEFAULT '',
    ADD COLUMN stopdesk_point text NOT NULL DEFAULT '';
-- Backfill only where the client row still points at the order's wilaya.
UPDATE orders o
SET state_code = COALESCE(c.state_code, ''), city = COALESCE(c.city, ''), stopdesk_point = COALESCE(c.stopdesk_point, '')
FROM clients c
WHERE c.id = o.client_id AND c.state = o.state;

-- +goose Down
ALTER TABLE orders DROP COLUMN state_code, DROP COLUMN city, DROP COLUMN stopdesk_point;

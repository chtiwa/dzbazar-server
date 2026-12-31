-- +goose Up
-- The fee the courier actually charged per parcel, used only for dashboard
-- revenue. Additive: the checkout and shipping paths never read or write it.
ALTER TABLE shops ADD COLUMN courier_pricing_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE orders ADD COLUMN courier_fee numeric;

-- +goose Down
ALTER TABLE orders DROP COLUMN courier_fee;
ALTER TABLE shops DROP COLUMN courier_pricing_enabled;

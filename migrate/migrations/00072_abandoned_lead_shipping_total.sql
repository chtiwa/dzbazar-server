-- +goose Up
ALTER TABLE public.abandoned_leads
  ADD COLUMN shipping_price numeric NOT NULL DEFAULT 0,
  ADD COLUMN total_price numeric NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE public.abandoned_leads
  DROP COLUMN IF EXISTS shipping_price,
  DROP COLUMN IF EXISTS total_price;

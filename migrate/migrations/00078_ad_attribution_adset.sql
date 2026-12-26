-- +goose Up
ALTER TABLE public.orders
  ADD COLUMN utm_term text NOT NULL DEFAULT '',
  ADD COLUMN adset_id text NOT NULL DEFAULT '';
ALTER TABLE public.abandoned_leads
  ADD COLUMN utm_term text NOT NULL DEFAULT '',
  ADD COLUMN adset_id text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE public.orders DROP COLUMN IF EXISTS utm_term, DROP COLUMN IF EXISTS adset_id;
ALTER TABLE public.abandoned_leads DROP COLUMN IF EXISTS utm_term, DROP COLUMN IF EXISTS adset_id;

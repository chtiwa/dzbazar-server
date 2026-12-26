-- +goose Up
ALTER TABLE public.orders ADD COLUMN from_abandoned boolean NOT NULL DEFAULT false;
ALTER TABLE public.abandoned_leads
  ADD COLUMN client_ip text NOT NULL DEFAULT '',
  ADD COLUMN client_user_agent text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE public.orders DROP COLUMN IF EXISTS from_abandoned;
ALTER TABLE public.abandoned_leads
  DROP COLUMN IF EXISTS client_ip,
  DROP COLUMN IF EXISTS client_user_agent;

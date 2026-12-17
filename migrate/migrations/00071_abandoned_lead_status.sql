-- +goose Up
ALTER TABLE public.abandoned_leads ADD COLUMN status text NOT NULL DEFAULT 'new';

-- +goose Down
ALTER TABLE public.abandoned_leads DROP COLUMN IF EXISTS status;

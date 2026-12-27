-- +goose Up
ALTER TABLE public.landing_page_images ADD COLUMN IF NOT EXISTS prompt text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE public.landing_page_images DROP COLUMN IF EXISTS prompt;

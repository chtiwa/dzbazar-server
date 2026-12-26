-- +goose Up
-- NULL = visit recorded before sources were tracked (not the same as 'organic').
ALTER TABLE public.page_visits ADD COLUMN source text;

-- +goose Down
ALTER TABLE public.page_visits DROP COLUMN IF EXISTS source;

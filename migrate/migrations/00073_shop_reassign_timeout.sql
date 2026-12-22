-- +goose Up
-- reassign_after_minutes 0 = off. Window hours are Algiers local time (UTC+1, no DST);
-- window_enabled false = sweep runs all day.
ALTER TABLE public.shops
  ADD COLUMN reassign_after_minutes integer NOT NULL DEFAULT 0,
  ADD COLUMN reassign_window_enabled boolean NOT NULL DEFAULT false,
  ADD COLUMN reassign_window_start smallint NOT NULL DEFAULT 10,
  ADD COLUMN reassign_window_end smallint NOT NULL DEFAULT 18;

-- +goose Down
ALTER TABLE public.shops
  DROP COLUMN IF EXISTS reassign_after_minutes,
  DROP COLUMN IF EXISTS reassign_window_enabled,
  DROP COLUMN IF EXISTS reassign_window_start,
  DROP COLUMN IF EXISTS reassign_window_end;

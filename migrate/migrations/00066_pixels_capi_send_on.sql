-- Which orders feed Meta CAPI Purchase: every ad order (all), only once confirmed (confirmed), or only once delivered (delivered).
-- +goose Up
ALTER TABLE pixels ADD COLUMN IF NOT EXISTS capi_send_on TEXT NOT NULL DEFAULT 'all';
ALTER TABLE pixels ADD CONSTRAINT pixels_capi_send_on_check CHECK (capi_send_on IN ('all','confirmed','delivered'));

-- +goose Down
ALTER TABLE pixels DROP CONSTRAINT IF EXISTS pixels_capi_send_on_check;
ALTER TABLE pixels DROP COLUMN IF EXISTS capi_send_on;

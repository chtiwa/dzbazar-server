-- +goose Up
-- Default true: existing shops keep today's behavior (fbp/ttp bans enforced).
ALTER TABLE public.shops ADD COLUMN ban_facebook_id_enabled boolean NOT NULL DEFAULT true;
ALTER TABLE public.shops ADD COLUMN ban_tiktok_id_enabled boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE public.shops DROP COLUMN IF EXISTS ban_tiktok_id_enabled;
ALTER TABLE public.shops DROP COLUMN IF EXISTS ban_facebook_id_enabled;

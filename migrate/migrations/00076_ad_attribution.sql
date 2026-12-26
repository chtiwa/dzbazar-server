-- +goose Up
ALTER TABLE public.orders
  ADD COLUMN utm_campaign text NOT NULL DEFAULT '',
  ADD COLUMN utm_content text NOT NULL DEFAULT '',
  ADD COLUMN campaign_id text NOT NULL DEFAULT '',
  ADD COLUMN ad_id text NOT NULL DEFAULT '';
ALTER TABLE public.abandoned_leads
  ADD COLUMN utm_campaign text NOT NULL DEFAULT '',
  ADD COLUMN utm_content text NOT NULL DEFAULT '',
  ADD COLUMN campaign_id text NOT NULL DEFAULT '',
  ADD COLUMN ad_id text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE public.orders
  DROP COLUMN IF EXISTS utm_campaign, DROP COLUMN IF EXISTS utm_content,
  DROP COLUMN IF EXISTS campaign_id, DROP COLUMN IF EXISTS ad_id;
ALTER TABLE public.abandoned_leads
  DROP COLUMN IF EXISTS utm_campaign, DROP COLUMN IF EXISTS utm_content,
  DROP COLUMN IF EXISTS campaign_id, DROP COLUMN IF EXISTS ad_id;

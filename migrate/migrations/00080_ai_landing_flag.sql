-- +goose Up
-- AI landing page generator, off until a super admin turns it on.
INSERT INTO public.feature_flags (created_at, updated_at, key, label, description, is_enabled)
VALUES (now(), now(), 'ai_landing_enabled', 'AI landing page generator', 'Generate landing page images with AI in Create Landing Page', false)
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM public.feature_flags WHERE key = 'ai_landing_enabled';

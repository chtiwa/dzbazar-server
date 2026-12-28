-- +goose Up
-- Standalone AI image page, off until a super admin turns it on.
INSERT INTO public.feature_flags (created_at, updated_at, key, label, description, is_enabled)
VALUES (now(), now(), 'ai_image_tool_enabled', 'AI image generator', 'Standalone AI image generator page', false)
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM public.feature_flags WHERE key = 'ai_image_tool_enabled';

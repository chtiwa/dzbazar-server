-- +goose Up
INSERT INTO public.permission_actions (name, resource, label) VALUES
    ('image_compressor.use', 'image_compressor', 'Use the image compressor'),
    ('ad_text.use', 'ad_text', 'Use the ad text generator');

INSERT INTO public.role_action_defaults (role, action, allow) VALUES
    ('owner', 'image_compressor.use', true),
    ('moderator', 'image_compressor.use', true),
    ('owner', 'ad_text.use', true),
    ('moderator', 'ad_text.use', true);

-- +goose Down
DELETE FROM public.role_action_defaults WHERE action IN ('image_compressor.use', 'ad_text.use');
DELETE FROM public.permission_actions WHERE name IN ('image_compressor.use', 'ad_text.use');

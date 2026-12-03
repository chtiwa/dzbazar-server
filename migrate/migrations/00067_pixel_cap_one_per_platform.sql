-- +goose Up
-- Only one pixel per platform can be active (00014 unique index), so selling
-- 3/10 pixels was meaningless. Cap = 1 per platform until multi-pixel exists.
UPDATE public.plans SET max_facebook_pixels = 1, max_tik_tok_pixels = 1
WHERE max_facebook_pixels > 1 OR max_tik_tok_pixels > 1;

-- +goose Down
-- Irreversible: original per-plan caps (2/3/10) not recoverable here.
SELECT 1;

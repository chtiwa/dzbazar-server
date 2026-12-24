-- Abandoned-leads search does `full_name ILIKE '%q%' OR phone_number LIKE '%q%'`;
-- leading wildcards can't use btree. Same fix as clients (00062).
-- +goose Up
CREATE INDEX idx_abandoned_leads_full_name_trgm ON abandoned_leads USING gin (full_name gin_trgm_ops);
CREATE INDEX idx_abandoned_leads_phone_number_trgm ON abandoned_leads USING gin (phone_number gin_trgm_ops);

-- +goose Down
DROP INDEX IF EXISTS idx_abandoned_leads_full_name_trgm;
DROP INDEX IF EXISTS idx_abandoned_leads_phone_number_trgm;

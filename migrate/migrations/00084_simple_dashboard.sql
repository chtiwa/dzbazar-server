-- +goose Up
-- Display preference only: off keeps the detailed dashboard.
ALTER TABLE shops ADD COLUMN simple_dashboard_enabled boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE shops DROP COLUMN simple_dashboard_enabled;

-- +goose Up
-- Response headers per snapshot, and the per-part comparison per diff.
-- NULL means the row was written before this migration.
ALTER TABLE snapshot ADD COLUMN headers_json TEXT;
ALTER TABLE diff ADD COLUMN status_match BOOLEAN;
ALTER TABLE diff ADD COLUMN headers_match BOOLEAN;
ALTER TABLE diff ADD COLUMN body_match BOOLEAN;
ALTER TABLE diff ADD COLUMN header_changes_json TEXT;

-- +goose Down
ALTER TABLE diff DROP COLUMN header_changes_json;
ALTER TABLE diff DROP COLUMN body_match;
ALTER TABLE diff DROP COLUMN headers_match;
ALTER TABLE diff DROP COLUMN status_match;
ALTER TABLE snapshot DROP COLUMN headers_json;

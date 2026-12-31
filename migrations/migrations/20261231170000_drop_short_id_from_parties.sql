-- +goose Up
-- Nothing reads short IDs any more. This also drops idx_parties_short_id and unique_parties_short_id.
ALTER TABLE parties DROP COLUMN short_id;

-- +goose Down
-- The old default has only 7 characters, so with many parties it can give two of them the same ID. Existing parties get
-- UUIDs instead.
ALTER TABLE parties ADD COLUMN short_id text NOT NULL DEFAULT gen_random_uuid()::text;
ALTER TABLE parties ALTER COLUMN short_id SET DEFAULT substring(md5(random()::text), 0, 8);
CREATE INDEX idx_parties_short_id ON parties(short_id);
ALTER TABLE parties ADD CONSTRAINT unique_parties_short_id UNIQUE(short_id);

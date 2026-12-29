-- +goose NO TRANSACTION
-- Each statement locks its table only briefly. One transaction would hold all the locks until the end, and could deadlock
-- with an app that is still running.

-- +goose Up
-- AT TIME ZONE 'UTC' removes the zone, and Postgres then read the result in the time zone of the session. That stored the
-- wrong time unless the session was in UTC.
ALTER TABLE accounts ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE invitations ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE movies ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE notifications ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE parties ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE party_members ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE party_movies ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE profiles ALTER COLUMN created_at SET DEFAULT clock_timestamp();

-- +goose Down
ALTER TABLE accounts ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');
ALTER TABLE invitations ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');
ALTER TABLE movies ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');
ALTER TABLE notifications ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');
ALTER TABLE parties ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');
ALTER TABLE party_members ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');
ALTER TABLE party_movies ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');
ALTER TABLE profiles ALTER COLUMN created_at SET DEFAULT (clock_timestamp() AT TIME ZONE 'UTC');

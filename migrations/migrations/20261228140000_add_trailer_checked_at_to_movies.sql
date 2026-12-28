-- +goose Up
-- The last time TMDB was asked for the movie's trailer. It is NULL for movies saved before this column existed, so their
-- trailer is looked up the next time somebody opens them.
ALTER TABLE movies ADD COLUMN trailer_checked_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE movies DROP COLUMN trailer_checked_at;

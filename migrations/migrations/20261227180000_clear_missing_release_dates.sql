-- +goose Up
-- Movies without a release date were saved with Go's zero time instead of NULL.
UPDATE movies SET release_date = NULL WHERE release_date = '0001-01-01';

-- +goose Down
-- NULL was always allowed, so the rows can stay as they are.
SELECT 'down SQL query';

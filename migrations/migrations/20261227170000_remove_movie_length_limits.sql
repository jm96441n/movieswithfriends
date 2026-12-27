-- +goose Up
-- These come from TMDB, which does not keep to the limits the columns had.
ALTER TABLE movies
    ALTER COLUMN title TYPE TEXT,
    ALTER COLUMN poster_url TYPE TEXT,
    ALTER COLUMN trailer_url TYPE TEXT;

-- +goose Down
-- Values over the old limits must not stop the rollback. A title is still useful when cut off, but a URL is not, so those
-- become what the app stores for movies without a poster or trailer.
ALTER TABLE movies
    ALTER COLUMN title TYPE VARCHAR(100) USING left(title, 100),
    ALTER COLUMN poster_url TYPE VARCHAR(100) USING CASE
        WHEN length(poster_url) > 100 THEN 'https://placehold.co/270x400?text=No+Poster+Available'
        ELSE poster_url
    END,
    ALTER COLUMN trailer_url TYPE VARCHAR(255) USING CASE
        WHEN length(trailer_url) > 255 THEN ''
        ELSE trailer_url
    END;

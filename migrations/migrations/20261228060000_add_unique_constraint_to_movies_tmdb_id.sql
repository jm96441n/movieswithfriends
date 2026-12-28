-- +goose Up
-- Two requests that saved the same movie at once could both insert it. Nothing may add a duplicate between the merge and
-- the constraint. Adding a movie to a party locks party_movies before movies, so this does too. Some reads lock them the
-- other way around, so party_movies stays readable to avoid a deadlock with those.
LOCK TABLE party_movies IN SHARE ROW EXCLUSIVE MODE;
LOCK TABLE movies IN ACCESS EXCLUSIVE MODE;

-- A party can have several copies of a movie. Keep the one that got furthest, as the enum is ordered unwatched, selected,
-- watched, and prefer one with a watch date. Rows without a party are not duplicates of each other.
DELETE FROM party_movies
WHERE id IN (
    SELECT id
    FROM (
        SELECT
            party_movies.id,
            row_number() OVER (
                PARTITION BY party_movies.id_party, movies.tmdb_id
                ORDER BY party_movies.watch_status DESC, party_movies.watch_date ASC NULLS LAST, party_movies.created_at, party_movies.id
            ) AS position
        FROM party_movies
        JOIN movies ON movies.id_movie = party_movies.id_movie
        WHERE party_movies.id_party IS NOT NULL
    ) copies
    WHERE position > 1
);

-- The oldest row of each movie stays.
UPDATE party_movies
SET id_movie = kept.id_movie
FROM movies
JOIN (SELECT tmdb_id, min(id_movie) AS id_movie FROM movies GROUP BY tmdb_id) kept ON kept.tmdb_id = movies.tmdb_id
WHERE party_movies.id_movie = movies.id_movie
AND movies.id_movie <> kept.id_movie;

DELETE FROM movies
USING movies older
WHERE older.tmdb_id = movies.tmdb_id
AND older.id_movie < movies.id_movie;

ALTER TABLE movies ADD CONSTRAINT unique_movies_tmdb_id UNIQUE (tmdb_id);
-- The constraint has its own index.
DROP INDEX idx_movies_tmdb_id;

-- +goose Down
-- The merged rows stay merged.
CREATE INDEX idx_movies_tmdb_id ON movies(tmdb_id);
ALTER TABLE movies DROP CONSTRAINT unique_movies_tmdb_id;

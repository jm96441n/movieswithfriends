package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/metrics"
)

type MoviesRepository struct {
	db *pgxpool.Pool
}

func NewMoviesRepository(db *pgxpool.Pool) *MoviesRepository {
	return &MoviesRepository{db: db}
}

type FullName struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

// GetMovieResult has zero values for details of the movie that are not known.
type GetMovieResult struct {
	ID    int
	Title string
	// ReleaseDate is formatted as YYYY-MM-DD.
	ReleaseDate string
	Overview    string
	Tagline     string
	PosterURL   string
	TrailerURL  string
	Runtime     int
	Rating      float64
	Genres      []string
	TMDBID      int
	Budget      *int
}

const (
	findMovieByIDQuery = `
  SELECT 
    id_movie, 
    title, 
    coalesce(to_char(release_date, 'YYYY-MM-DD'), ''),
    overview, 
    tagline, 
    poster_url, 
    tmdb_id, 
    coalesce(trailer_url, ''),
    coalesce(runtime, 0),
    genres,
    budget
  FROM movies WHERE %s = $1`
)

type GetAssignFn func(*GetMovieResult)

// GetMovieByTMDBID returns a movie from the database by its TMDB ID
func (p *MoviesRepository) GetMovieByTMDBID(ctx context.Context, id int, assignFn GetAssignFn) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MoviesRepository.GetMovieByTMDBID")
	defer span.End()
	query := fmt.Sprintf(findMovieByIDQuery, "tmdb_id")
	return p.getMovieBySomeID(ctx, id, assignFn, query)
}

// GetMovieByID returns a movie from the database by its ID
func (p *MoviesRepository) GetMovieByID(ctx context.Context, id int, assignFn GetAssignFn) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MoviesRepository.GetMovieByID")
	defer span.End()
	query := fmt.Sprintf(findMovieByIDQuery, "id_movie")
	return p.getMovieBySomeID(ctx, id, assignFn, query)
}

func (p *MoviesRepository) getMovieBySomeID(ctx context.Context, id int, assignFn GetAssignFn, query string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MoviesRepository.getMovieBySomeID")
	defer span.End()
	row := p.db.QueryRow(ctx, query, id)

	res := &GetMovieResult{}
	err := row.Scan(&res.ID, &res.Title, &res.ReleaseDate, &res.Overview, &res.Tagline, &res.PosterURL, &res.TMDBID, &res.TrailerURL, &res.Runtime, &res.Genres, &res.Budget)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoRecord
		}

		return err
	}

	assignFn(res)

	return nil
}

// The update changes nothing. It is there because DO NOTHING would not return the ID of the existing movie.
const insertMovieQuery = `INSERT INTO movies(
  title,
  release_date,
  overview,
  tagline,
  poster_url,
  tmdb_id,
  trailer_url,
  rating,
  runtime,
  genres,
  budget,
  trailer_checked_at
  ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now())
  ON CONFLICT (tmdb_id) DO UPDATE SET title = movies.title
  RETURNING id_movie`

type CreateMovieParams struct {
	Title       string
	ReleaseDate string
	Overview    string
	Tagline     string
	PosterURL   string
	TrailerURL  string
	URL         string
	Runtime     int
	Rating      float64
	Genres      []string
	GenreIDs    []int
	TMDBID      int
	Budget      int
}

// CreateMovie saves the movie and returns its ID. The trailer counts as checked now, even if there is none. If a movie with
// the same TMDB ID exists, that one is left as it is and its ID is returned.
func (p *MoviesRepository) CreateMovie(ctx context.Context, createParams CreateMovieParams) (int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MoviesRepository.CreateMovie")
	defer span.End()

	// The date is saved as NULL when it is not known.
	var releaseDate *time.Time
	if createParams.ReleaseDate != "" {
		date, err := time.Parse(time.DateOnly, createParams.ReleaseDate)
		if err != nil {
			return 0, err
		}
		releaseDate = &date
	}

	var movieID int

	err := p.db.QueryRow(ctx, insertMovieQuery,
		createParams.Title,
		releaseDate,
		createParams.Overview,
		createParams.Tagline,
		createParams.PosterURL,
		createParams.TMDBID,
		createParams.TrailerURL,
		createParams.Rating,
		createParams.Runtime,
		createParams.Genres,
		createParams.Budget,
	).Scan(&movieID)
	if err != nil {
		return 0, err
	}

	return movieID, nil
}

const claimTrailerCheckQuery = `UPDATE movies SET trailer_checked_at = now()
WHERE id_movie = $1
  AND coalesce(trailer_url, '') = ''
  AND (trailer_checked_at IS NULL OR trailer_checked_at <= now() - $2::interval)`

// ClaimTrailerCheck returns whether the caller should look for the trailer of the movie. That is the case if the movie has no
// trailer and nobody claimed the check during the interval. Only one of several callers at the same time gets true.
func (p *MoviesRepository) ClaimTrailerCheck(ctx context.Context, id int, interval time.Duration) (bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MoviesRepository.ClaimTrailerCheck")
	defer span.End()

	res, err := p.db.Exec(ctx, claimTrailerCheckQuery, id, interval)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() > 0, nil
}

const saveMissingTrailerQuery = `UPDATE movies SET trailer_url = $2 WHERE id_movie = $1 AND coalesce(trailer_url, '') = ''`

// SaveMissingTrailer saves the trailer of the movie, unless it already has one.
func (p *MoviesRepository) SaveMissingTrailer(ctx context.Context, id int, trailerURL string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MoviesRepository.SaveMissingTrailer")
	defer span.End()

	_, err := p.db.Exec(ctx, saveMissingTrailerQuery, id, trailerURL)
	return err
}

const getMovieTMDBIDsFromPartyQuery = `select movies.tmdb_id from movies
join party_movies on movies.id_movie = party_movies.id_movie
where party_movies.id_party = $1 AND movies.tmdb_id = any($2);`

func (p *MoviesRepository) GetMovieTMDBIDsFromParty(ctx context.Context, partyID int, tmdbIDs []int, assignFn func(int)) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MoviesRepository.GetMovieTMDBIDsFromParty")
	defer span.End()
	rows, err := p.db.Query(ctx, getMovieTMDBIDsFromPartyQuery, partyID, tmdbIDs)
	if err != nil {
		return err
	}

	var id int

	for rows.Next() {
		err := rows.Scan(&id)
		if err != nil {
			return err
		}
		assignFn(id)
	}

	if err := rows.Err(); err != nil {
		return err
	}

	return nil
}

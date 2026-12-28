package partymgmt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
)

type FullName struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

type Movie struct {
	ID          int
	Title       string
	ReleaseDate string
	Overview    string
	Tagline     string
	PosterURL   string
	TrailerURL  string
	Runtime     int
	Rating      float64
	Genres      []string
	TMDBID      int
	AddedBy     FullName
	Budget      int
}

type movieFetcher interface {
	Search(ctx context.Context, searchTerm string, page int) (SearchResults, error)
	GetMovie(ctx context.Context, tmdbID int) (*TMDBMovie, error)
	GetTrailer(ctx context.Context, tmdbID int) (string, error)
	GetGenre(int) (Genre, error)
}

// trailerCheckInterval is how long to wait before asking TMDB again for the trailer of a movie. It is short enough that a
// trailer missed during an outage appears soon, and long enough that a movie that has none costs few requests.
const trailerCheckInterval = time.Hour

type MovieService struct {
	db         *store.MoviesRepository
	tmdbClient movieFetcher
}

func NewMovieService(client *TMDBClient, moviesRepository *store.MoviesRepository) *MovieService {
	return &MovieService{
		tmdbClient: client,
		db:         moviesRepository,
	}
}

func (m *MovieService) SearchMovies(ctx context.Context, logger *slog.Logger, searchTerm string) ([]TMDBMovie, error) {
	logger.InfoContext(ctx, "searching tmdb", slog.String("term", searchTerm))

	result, err := m.tmdbClient.Search(ctx, searchTerm, 1)
	if err != nil {
		return nil, err
	}

	logger.InfoContext(ctx, "tmdb search returned", slog.String("term", searchTerm), slog.Int("count", len(result.Movies)))

	for idx := range result.Movies {
		result.Movies[idx].URL = fmt.Sprintf("/movies/%d", result.Movies[idx].TMDBID)
		if result.Movies[idx].PosterURL != "" {
			result.Movies[idx].PosterURL = fmt.Sprintf("https://image.tmdb.org/t/p/w500/%s", result.Movies[idx].PosterURL)
		} else {
			result.Movies[idx].PosterURL = "https://placehold.co/270x400?text=No+Poster+Available"
		}
		result.Movies[idx].Genres = make([]Genre, 0, len(result.Movies[idx].GenreIDs))
		for _, genreID := range result.Movies[idx].GenreIDs {
			genre, err := m.tmdbClient.GetGenre(genreID)
			if err != nil {
				logger.ErrorContext(ctx, "Failed to get genre", slog.Any("err", err), slog.Any("genreID", genreID))
				continue
			}
			result.Movies[idx].Genres = append(result.Movies[idx].Genres, genre)
		}
	}

	return result.Movies, nil
}

func (m *MovieService) GetMovieTMDBIDsFromCurrentParty(ctx context.Context, logger *slog.Logger, partyID int, movies []TMDBMovie) (map[int]struct{}, error) {
	tmdbIDs := make([]int, 0, len(movies))
	for _, movie := range movies {
		tmdbIDs = append(tmdbIDs, movie.TMDBID)
	}

	movieIDSet := make(map[int]struct{})
	err := m.db.GetMovieTMDBIDsFromParty(ctx, partyID, tmdbIDs, func(id int) {
		movieIDSet[id] = struct{}{}
	})
	if err != nil {
		logger.ErrorContext(ctx, "Failed to get movie tmdbids from party", slog.Any("err", err), slog.Any("partyID", partyID))
		return nil, err
	}

	return movieIDSet, nil
}

type MovieID struct {
	TMDBID  *int
	MovieID *int
}

func (m MovieID) validate() error {
	if m.TMDBID == nil && m.MovieID == nil {
		return errors.New("TMDBID or MovieID must be set")
	}

	if m.TMDBID != nil && m.MovieID != nil {
		return errors.New("only one of TMDBID or MovieID must be set")
	}

	return nil
}

var ErrMovieDoesNotExist = errors.New("Movie cannot be found")

func (m *MovieService) GetMovie(ctx context.Context, movieID MovieID) (Movie, error) {
	ctx, span, labeler := metrics.SpanFromContext(ctx, "MovieService.GetMovie")
	defer span.End()
	movie := Movie{}
	err := movieID.validate()
	if err != nil {
		return Movie{}, err
	}

	switch {
	case movieID.TMDBID != nil:
		err = m.db.GetMovieByTMDBID(ctx, *movieID.TMDBID, convertGetResultToMovie(ctx, &movie))
	case movieID.MovieID != nil:
		err = m.db.GetMovieByID(ctx, *movieID.MovieID, convertGetResultToMovie(ctx, &movie))
	}

	if errors.Is(err, store.ErrNoRecord) {
		labeler.Add(metrics.ErrorTypeAttribute("ErrMovieDoesNotExist"))
		labeler.Add(metrics.ErrorOccurredAttribute())
		return Movie{}, fmt.Errorf("%w: %s", ErrMovieDoesNotExist, err)
	}

	if err != nil {
		labeler.Add(metrics.ErrorOccurredAttribute())
		return Movie{}, fmt.Errorf("failed to get movie: %w", err)
	}

	return movie, nil
}

// FindMissingTrailer returns the trailer URL of a movie from GetMovie. If the movie has none, it asks TMDB, but not more often
// than every trailerCheckInterval, no matter how many people open the movie. Failures are only logged, because the movie can
// be shown without its trailer.
func (m *MovieService) FindMissingTrailer(ctx context.Context, logger *slog.Logger, movie Movie) string {
	if movie.TrailerURL != "" {
		return movie.TrailerURL
	}

	ctx, span, labeler := metrics.SpanFromContext(ctx, "MovieService.FindMissingTrailer")
	defer span.End()
	logger = logger.With(slog.Int("movieID", movie.ID), slog.Int("tmdb_id", movie.TMDBID))
	warn := func(msg string, err error) {
		labeler.Add(metrics.ErrorOccurredAttribute())
		logger.WarnContext(ctx, msg, slog.Any("error", err))
	}

	claimed, err := m.db.ClaimTrailerCheck(ctx, movie.ID, trailerCheckInterval)
	if err != nil {
		// Nothing is wrong if the user left the page.
		if !errors.Is(ctx.Err(), context.Canceled) {
			warn("failed to claim trailer check", err)
		}
		return ""
	}
	if !claimed {
		return ""
	}

	// Nobody else asks TMDB during the interval, so finish even if the user leaves the page or reloads it.
	ctx = context.WithoutCancel(ctx)

	trailerURL, err := m.tmdbClient.GetTrailer(ctx, movie.TMDBID)
	if err != nil {
		warn("failed to get missing trailer", err)
		return ""
	}
	if trailerURL == "" {
		return ""
	}

	err = m.db.SaveMissingTrailer(ctx, movie.ID, trailerURL)
	if err != nil {
		warn("failed to save missing trailer", err)
	}
	return trailerURL
}

// GetOrCreateMovie returns the ID of the movie, after saving it if only TMDB knows it. A MovieID that is set is returned
// without checking that the movie exists. Errors are not logged, that is up to the caller.
func (m *MovieService) GetOrCreateMovie(ctx context.Context, logger *slog.Logger, movieID MovieID) (int, error) {
	ctx, span, labeler := metrics.SpanFromContext(ctx, "MovieService.GetOrCreateMovie")
	defer span.End()
	err := movieID.validate()
	if err != nil {
		labeler.Add(metrics.ErrorOccurredAttribute())
		return 0, err
	}

	if movieID.MovieID != nil {
		return *movieID.MovieID, nil
	}

	// Another request can save the movie after this lookup. Both then ask TMDB, but CreateMovie returns the same ID to both.
	movie, err := m.GetMovie(ctx, movieID)
	if errors.Is(err, ErrMovieDoesNotExist) {
		// we know tmdbid is set from the validate call earlier
		id, err := m.CreateMovie(ctx, logger, *movieID.TMDBID)
		if err != nil {
			labeler.Add(metrics.ErrorOccurredAttribute())
			return 0, err
		}

		return id, nil
	}

	if err != nil {
		labeler.Add(metrics.ErrorOccurredAttribute())
		return 0, err
	}

	// movie exists so we just return it
	return movie.ID, nil
}

func convertGetResultToMovie(ctx context.Context, movie *Movie) store.GetAssignFn {
	return func(res *store.GetMovieResult) {
		_, span, _ := metrics.SpanFromContext(ctx, "convertGetResultToMovie")
		defer span.End()
		budget := 0
		if res.Budget != nil {
			budget = *res.Budget
		}
		movie.ID = res.ID
		movie.Title = res.Title
		movie.ReleaseDate = res.ReleaseDate
		movie.Overview = res.Overview
		movie.Tagline = res.Tagline
		movie.PosterURL = res.PosterURL
		movie.TrailerURL = res.TrailerURL
		movie.Runtime = res.Runtime
		movie.Rating = res.Rating
		movie.Genres = res.Genres
		movie.TMDBID = res.TMDBID
		movie.Budget = budget
	}
}

// CreateMovie does not log its errors, that is up to the caller.
func (m *MovieService) CreateMovie(ctx context.Context, logger *slog.Logger, tmdbID int) (int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "MovieService.CreateMovie")
	defer span.End()
	movie := Movie{}
	err := m.db.GetMovieByTMDBID(ctx, tmdbID, convertGetResultToMovie(ctx, &movie))
	// zero value means it's been set so movie exists
	if movie.ID > 0 {
		logger.InfoContext(ctx, "movie found in db", slog.Any("movie", movie.Title))
		return movie.ID, nil
	}

	if !errors.Is(err, store.ErrNoRecord) {
		return 0, fmt.Errorf("failed to get movie by TMDB ID %d: %w", tmdbID, err)
	}

	tmdbMovie, err := m.tmdbClient.GetMovie(ctx, tmdbID)
	if err != nil {
		return 0, fmt.Errorf("failed to get movie %d from TMDB: %w", tmdbID, err)
	}

	movieID, err := m.db.CreateMovie(ctx, tmdbMovie.ToStoreMovie())
	if err != nil {
		return 0, fmt.Errorf("failed to create movie %q: %w", tmdbMovie.Title, err)
	}
	logger.InfoContext(ctx, "movie saved in db", slog.Any("movieID", movieID))

	return movieID, nil
}

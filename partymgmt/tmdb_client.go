package partymgmt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
)

// The limits on calls made during a user's request must stay well below the server's write timeout, because all retries of a
// failing request take longer than that, and the user would get no response.
const (
	// searchTimeout is short, because the user is waiting while typing. It leaves time for one retry.
	searchTimeout = 3 * time.Second
	// movieTimeout limits a whole GetMovie call, including the trailer. It leaves time for two retries.
	movieTimeout = 5 * time.Second
	// trailerTimeout leaves time for one retry, unless the movie request used up most of movieTimeout.
	trailerTimeout = 3 * time.Second
)

// genresTimeout limits the genre request at startup, when no user is waiting. It leaves time for all retries if TMDB
// fails quickly.
const genresTimeout = 30 * time.Second

type TMDBClient struct {
	client     *retryablehttp.Client
	tmdbKey    string
	baseURL    string
	genreCache genreCache
	logger     *slog.Logger
}

type genreCache struct {
	genres map[int]Genre
}

type trailerResults struct {
	Results []struct {
		Key  string `json:"key"`
		Type string `json:"type"`
	} `json:"results"`
}

type SearchResults struct {
	Movies []TMDBMovie `json:"results"`
	Page   int         `json:"page"`
}

type TMDBMovie struct {
	Title       string `json:"title"`
	ReleaseDate string `json:"release_date"`
	Overview    string `json:"overview"`
	Tagline     string `json:"tagline"`
	PosterURL   string `json:"poster_path"`
	TrailerURL  string `json:"trailer_url"`
	URL         string
	ID          int
	Runtime     int     `json:"runtime"`
	Rating      float64 `json:"vote_average"`
	Genres      []Genre `json:"genres"`
	GenreIDs    []int   `json:"genre_ids"`
	TMDBID      int     `json:"id"`
	Budget      int     `json:"budget"`
}

type Genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// NewTMDBClient loads the movie genres from TMDB before it returns. It fails if TMDB rejects the request, such as for a wrong
// API key.
func NewTMDBClient(ctx context.Context, baseURL, apiKey string, logger *slog.Logger) (*TMDBClient, error) {
	httpClient := retryablehttp.NewClient()
	httpClient.Logger = retryLogger{logger}
	client := &TMDBClient{
		client:     httpClient,
		baseURL:    baseURL,
		tmdbKey:    apiKey,
		genreCache: genreCache{genres: make(map[int]Genre)},
		logger:     logger,
	}
	err := client.fillCache(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to load genres from TMDB: %w", err)
	}
	return client, nil
}

// retryLogger keeps requests that were canceled, such as when the user leaves the page, or that ran out of time from being
// logged as errors. The caller gets the error and decides how to log it.
type retryLogger struct{ *slog.Logger }

func (l retryLogger) Error(msg string, keysAndValues ...any) {
	for _, value := range keysAndValues {
		if err, ok := value.(error); ok && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			l.Logger.Info(msg, keysAndValues...)
			return
		}
	}
	l.Logger.Error(msg, keysAndValues...)
}

func (t *TMDBClient) GetGenre(genreID int) (Genre, error) {
	if genre, ok := t.genreCache.genres[genreID]; ok {
		return genre, nil
	}
	return Genre{}, fmt.Errorf("genre not found")
}

type GenreList struct {
	Genres []Genre `json:"genres"`
}

func (t *TMDBClient) fillCache(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, genresTimeout)
	defer cancel()

	genres := GenreList{}
	_, err := t.getJSON(ctx, fmt.Sprintf("%s/genre/movie/list?language=en", t.baseURL), &genres)
	if err != nil {
		return err
	}
	if len(genres.Genres) == 0 {
		// Genres only label the search results, so the app is usable without them.
		t.logger.WarnContext(ctx, "tmdb returned no genres, continuing without them")
	}
	for _, genre := range genres.Genres {
		t.genreCache.genres[genre.ID] = genre
	}
	return nil
}

func (t *TMDBClient) Search(ctx context.Context, term string, page int) (SearchResults, error) {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	term = url.QueryEscape(term)
	req, err := t.newRequest(ctx, http.MethodGet, fmt.Sprintf("%s/search/movie?query=%s&page=%d", t.baseURL, term, page))
	if err != nil {
		return SearchResults{}, err
	}

	res, err := t.client.Do(req)
	if err != nil {
		return SearchResults{}, err
	}

	defer res.Body.Close()

	// TODO: use a limited reader here
	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return SearchResults{}, err
	}

	if res.StatusCode != http.StatusOK {
		return SearchResults{}, fmt.Errorf("tmdb search failed: status %d: %s", res.StatusCode, respBody)
	}

	result := SearchResults{}
	err = json.Unmarshal(respBody, &result)
	if err != nil {
		return SearchResults{}, err
	}
	return result, nil
}

// GetMovie returns ErrMovieDoesNotExist if TMDB does not know the movie. A movie whose videos cannot be loaded is returned
// without a trailer, unless ctx is done.
func (t *TMDBClient) GetMovie(ctx context.Context, id int) (*TMDBMovie, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "TMDBClient.GetMovie")
	defer span.End()

	requestCtx, cancel := context.WithTimeout(ctx, movieTimeout)
	defer cancel()

	result := &TMDBMovie{}
	status, err := t.getJSON(requestCtx, fmt.Sprintf("%s/movie/%d?append_to_response=credits", t.baseURL, id), result)
	if status == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %w", ErrMovieDoesNotExist, err)
	}
	if err != nil {
		return nil, err
	}

	if result.PosterURL != "" {
		result.PosterURL = fmt.Sprintf("https://image.tmdb.org/t/p/w500%s", result.PosterURL)
	} else {
		result.PosterURL = "https://placehold.co/270x400?text=No+Poster+Available"
	}

	trailers := trailerResults{}
	trailerCtx, cancelTrailer := context.WithTimeout(requestCtx, trailerTimeout)
	defer cancelTrailer()
	_, err = t.getJSON(trailerCtx, fmt.Sprintf("%s/movie/%d/videos", t.baseURL, id), &trailers)
	if err != nil {
		// Not requestCtx: running out of time costs the trailer, not the movie.
		if ctx.Err() != nil {
			return nil, err
		}
		t.logger.WarnContext(ctx, "failed to get trailer, continuing without it", slog.Int("tmdb_id", id), slog.Any("error", err))
		return result, nil
	}

	for _, trailer := range trailers.Results {
		if trailer.Type == "Trailer" {
			result.TrailerURL = fmt.Sprintf("https://www.youtube.com/watch?v=%s", trailer.Key)
			break
		}
	}

	return result, nil
}

// getJSON decodes the response into result. Any status other than 200 is an error. The error leaves out the response body,
// because errors are logged and the body is not ours. The returned status is 0 if there was no response.
func (t *TMDBClient) getJSON(ctx context.Context, url string, result any) (int, error) {
	req, err := t.newRequest(ctx, http.MethodGet, url)
	if err != nil {
		return 0, err
	}

	res, err := t.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return res.StatusCode, fmt.Errorf("tmdb request failed: status %d", res.StatusCode)
	}

	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return res.StatusCode, err
	}
	return res.StatusCode, json.Unmarshal(respBody, result)
}

func (t *TMDBClient) newRequest(ctx context.Context, method, url string) (*retryablehttp.Request, error) {
	req, err := retryablehttp.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Add("accept", "application/json")
	req.Header.Add("Authorization", "Bearer "+t.tmdbKey)
	return req, nil
}

func (t *TMDBMovie) ToStoreMovie() store.CreateMovieParams {
	genres := make([]string, len(t.Genres))
	for i, genre := range t.Genres {
		genres[i] = genre.Name
	}

	return store.CreateMovieParams{
		Title:       t.Title,
		ReleaseDate: t.ReleaseDate,
		Overview:    t.Overview,
		Tagline:     t.Tagline,
		PosterURL:   t.PosterURL,
		TMDBID:      t.TMDBID,
		TrailerURL:  t.TrailerURL,
		Runtime:     t.Runtime,
		Rating:      t.Rating,
		Genres:      genres,
		Budget:      t.Budget,
	}
}

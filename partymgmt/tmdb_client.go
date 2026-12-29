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
	"regexp"
	"strings"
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
	// trailerLookupTimeout limits a GetTrailer call. It is too short for a retry, unless TMDB asks for one at once,
	// because the page is complete without the trailer.
	trailerLookupTimeout = time.Second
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
	Title       string  `json:"title"`
	ReleaseDate string  `json:"release_date"`
	Overview    string  `json:"overview"`
	Tagline     string  `json:"tagline"`
	PosterURL   string  `json:"poster_path"`
	TrailerURL  string  `json:"trailer_url"`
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
	httpClient.CheckRetry = func(ctx context.Context, res *http.Response, err error) (bool, error) {
		retry, policyErr := retryablehttp.DefaultRetryPolicy(ctx, res, err)
		failed := ctx.Value(failedAttemptsKey{}).(*int)
		wait := httpClient.Backoff(httpClient.RetryWaitMin, httpClient.RetryWaitMax, *failed, res)
		*failed++
		// After the last attempt, asking for another retry would replace TMDB's status with a "giving up" error.
		if *failed > httpClient.RetryMax {
			retry = false
		}
		// Without time for a retry, waiting for it would only delay the caller and hide why the request failed.
		if deadline, ok := ctx.Deadline(); ok && retry && time.Until(deadline) <= wait {
			return false, nil
		}
		return retry, policyErr
	}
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

// failedAttemptsKey is the context key for the number of failed attempts of one request, an *int. newRequest sets it, because
// CheckRetry needs the number to know the next wait, and gets only the request's context.
type failedAttemptsKey struct{}

// retryLogger logs failed attempts as info. The caller gets an error in the end and decides how to log it. It leaves out the
// queries of URLs, like errorWithoutQueries.
type retryLogger struct{ *slog.Logger }

func (l retryLogger) Error(msg string, keysAndValues ...any) {
	l.Info(msg, withoutQueries(keysAndValues)...)
}

func (l retryLogger) Debug(msg string, keysAndValues ...any) {
	l.Logger.Debug(msg, withoutQueries(keysAndValues)...)
}

func withoutQueries(values []any) []any {
	cleaned := make([]any, len(values))
	for i, value := range values {
		switch value := value.(type) {
		case string:
			cleaned[i] = urlQuery.ReplaceAllString(value, "")
		case error:
			cleaned[i] = errorWithoutQueries{value}
		default:
			cleaned[i] = value
		}
	}
	return cleaned
}

// urlQuery matches the query of a URL inside a longer text.
var urlQuery = regexp.MustCompile(`\?[^\s"]*`)

// errorWithoutQueries leaves the queries of URLs out of the message, because they contain what users search for.
type errorWithoutQueries struct{ error }

func (e errorWithoutQueries) Error() string { return urlQuery.ReplaceAllString(e.error.Error(), "") }

func (e errorWithoutQueries) Unwrap() error { return e.error }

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

	result := SearchResults{}
	_, err := t.getJSON(ctx, fmt.Sprintf("%s/search/movie?query=%s&page=%d", t.baseURL, url.QueryEscape(term), page), &result)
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

	trailerCtx, cancelTrailer := context.WithTimeout(requestCtx, trailerTimeout)
	defer cancelTrailer()
	result.TrailerURL, err = t.findTrailer(trailerCtx, id)
	if err != nil {
		// Not requestCtx: running out of time costs the trailer, not the movie.
		if ctx.Err() != nil {
			return nil, err
		}
		t.logger.WarnContext(ctx, "failed to get trailer, continuing without it", slog.Int("tmdb_id", id), slog.Any("error", err))
	}

	return result, nil
}

// GetTrailer returns the URL of the movie's trailer, or an empty string if TMDB has none.
func (t *TMDBClient) GetTrailer(ctx context.Context, id int) (string, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "TMDBClient.GetTrailer")
	defer span.End()

	ctx, cancel := context.WithTimeout(ctx, trailerLookupTimeout)
	defer cancel()
	return t.findTrailer(ctx, id)
}

// findTrailer is GetTrailer without a time limit.
func (t *TMDBClient) findTrailer(ctx context.Context, id int) (string, error) {
	trailers := trailerResults{}
	_, err := t.getJSON(ctx, fmt.Sprintf("%s/movie/%d/videos", t.baseURL, id), &trailers)
	if err != nil {
		return "", err
	}

	for _, trailer := range trailers.Results {
		if trailer.Type == "Trailer" {
			return fmt.Sprintf("https://www.youtube.com/watch?v=%s", trailer.Key), nil
		}
	}
	return "", nil
}

// getJSON decodes the response into result. Any status other than 200 is an error. The error leaves out the response body
// and the query of the URL, because errors are logged, the body is not ours and the query can be private. The returned status
// is 0 if there was no response.
func (t *TMDBClient) getJSON(ctx context.Context, url string, result any) (int, error) {
	req, err := t.newRequest(ctx, http.MethodGet, url)
	if err != nil {
		return 0, err
	}

	res, err := t.client.Do(req)
	if err != nil {
		return 0, errorWithoutQueries{err}
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return res.StatusCode, fmt.Errorf("tmdb request failed: status %d", res.StatusCode)
	}

	// TODO: use a limited reader here
	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return res.StatusCode, err
	}
	err = json.Unmarshal(respBody, result)
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		// A number that does not fit is quoted in full after the word "number".
		typeErr.Value, _, _ = strings.Cut(typeErr.Value, " ")
	}
	return res.StatusCode, err
}

func (t *TMDBClient) newRequest(ctx context.Context, method, url string) (*retryablehttp.Request, error) {
	ctx = context.WithValue(ctx, failedAttemptsKey{}, new(int))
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

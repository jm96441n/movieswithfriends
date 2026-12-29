package partymgmt_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

const (
	tmdbKey = "secret-tmdb-key"
	// tmdbErrorBody repeats the key, so a test fails when the body ends up in an error or a log.
	tmdbErrorBody = `{"success":false,"status_code":7,"status_message":"rejected ` + tmdbKey + `"}`
	genresBody    = `{"genres":[{"id":80,"name":"Crime"}]}`
	heatBody      = `{"id":949,"title":"Heat","poster_path":"/heat.jpg"}`
	// Both limits must stay well below the server's write timeout of 10 seconds.
	searchTimeLimit = 3 * time.Second
	movieTimeLimit  = 5 * time.Second
	// The genres are loaded at startup, so the write timeout does not matter.
	genresTimeLimit = 30 * time.Second
	// trailerTimeLimit is for the lookup of a missing trailer, which the movie page waits for.
	trailerTimeLimit = time.Second
)

// newTMDBTestClient returns a client for a fake TMDB that answers movie 949 with the handlers, and the client's log.
func newTMDBTestClient(t *testing.T, movie, videos http.HandlerFunc) (*partymgmt.TMDBClient, *bytes.Buffer) {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /genre/movie/list", respond(http.StatusOK, genresBody))
	mux.HandleFunc("GET /movie/949", movie)
	mux.HandleFunc("GET /movie/949/videos", videos)
	client, log, err := connectToTMDB(t, mux)
	testhelpers.Ok(t, err, "failed to create client")
	return client, log
}

func connectToTMDB(t *testing.T, tmdb http.Handler) (*partymgmt.TMDBClient, *bytes.Buffer, error) {
	t.Helper()

	server := httptest.NewServer(tmdb)
	t.Cleanup(server.Close)

	log := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	client, err := partymgmt.NewTMDBClient(t.Context(), server.URL, tmdbKey, logger)
	return client, log, err
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

func TestNewTMDBClient_LoadsGenres(t *testing.T) {
	t.Parallel()

	client, log, err := connectToTMDB(t, respond(http.StatusOK, genresBody))
	testhelpers.Ok(t, err, "failed to create client")
	genre, err := client.GetGenre(80)
	testhelpers.Ok(t, err, "failed to get genre")
	testhelpers.Equals(t, "Crime", genre.Name)
	testhelpers.Equals(t, 0, strings.Count(log.String(), "level=WARN"))
}

func TestNewTMDBClient_NoGenres(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{"empty list": `{"genres":[]}`, "no list": `{}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, log, err := connectToTMDB(t, respond(http.StatusOK, body))
			testhelpers.Ok(t, err, "expected the client without genres")
			testhelpers.Equals(t, 1, strings.Count(log.String(), "level=WARN"))
		})
	}
}

func TestNewTMDBClient_GenresRequestFails(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusNotImplemented} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()

			client, log, err := connectToTMDB(t, respond(status, tmdbErrorBody))
			if err == nil {
				t.Fatal("expected an error")
			}
			if client != nil {
				t.Error("expected no client")
			}
			if !strings.Contains(err.Error(), "genres from TMDB") || !strings.Contains(err.Error(), fmt.Sprint(status)) {
				t.Errorf("expected what failed and status %d in error %q", status, err)
			}
			if strings.Contains(err.Error(), "rejected") {
				t.Errorf("expected no response body in error %q", err)
			}
			assertNoTMDBKey(t, err, log)
		})
	}
}

// Nobody waits for a response at startup, so unlike the other calls this one has time for all retries.
func TestTMDBClient_LoadGenres_KeepsFailing(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		failure      roundTripFunc
		wantAttempts int
		wantErr      string
		wantTime     time.Duration
	}{
		"unavailable": {
			failure: func(*http.Request) (*http.Response, error) {
				return newResponse(http.StatusServiceUnavailable, tmdbErrorBody), nil
			},
			wantAttempts: 5,
			wantErr:      "status 503",
			wantTime:     15 * time.Second,
		},
		"never answers": {
			failure:      neverAnswer,
			wantAttempts: 1,
			wantErr:      context.DeadlineExceeded.Error(),
			wantTime:     genresTimeLimit,
		},
		"rate limited for a minute": {
			failure: func(*http.Request) (*http.Response, error) {
				res := newResponse(http.StatusTooManyRequests, tmdbErrorBody)
				res.Header.Set("Retry-After", "60")
				return res, nil
			},
			wantAttempts: 1,
			wantErr:      "status 429",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
			attempts := 0
			client.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				return tc.failure(r)
			}))
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				err := client.LoadGenres(t.Context())
				if err == nil {
					t.Fatal("expected an error")
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("expected %q in error %q", tc.wantErr, err)
				}
				testhelpers.Equals(t, tc.wantTime, time.Since(start))
				assertNoTMDBKey(t, err, log)
			})
			testhelpers.Equals(t, tc.wantAttempts, attempts)
		})
	}
}

// The client retries 429 and most 5xx statuses, which TestTMDBClient_KeepsFailing covers. This test only uses statuses that
// it does not retry.

func TestTMDBClient_GetMovie_MovieRequestFails(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		status      int
		wantMissing bool
	}{
		"unknown movie":   {status: http.StatusNotFound, wantMissing: true},
		"bad key":         {status: http.StatusUnauthorized},
		"not implemented": {status: http.StatusNotImplemented},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, respond(tc.status, tmdbErrorBody), respond(http.StatusOK, `{"results":[]}`))
			movie, err := client.GetMovie(t.Context(), 949)
			if err == nil {
				t.Fatalf("expected an error, got movie %+v", movie)
			}
			if movie != nil {
				t.Errorf("expected no movie, got %+v", movie)
			}
			if got := errors.Is(err, partymgmt.ErrMovieDoesNotExist); got != tc.wantMissing {
				t.Errorf("expected ErrMovieDoesNotExist: %t, got error %q", tc.wantMissing, err)
			}
			if !strings.Contains(err.Error(), fmt.Sprint(tc.status)) {
				t.Errorf("expected status %d in error %q", tc.status, err)
			}
			if strings.Contains(err.Error(), "rejected") {
				t.Errorf("expected no response body in error %q", err)
			}
			assertNoTMDBKey(t, err, log)
		})
	}
}

func TestTMDBClient_Search(t *testing.T) {
	t.Parallel()

	client, _ := newTMDBTestClient(t, http.NotFound, http.NotFound)
	client.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		testhelpers.Equals(t, "/search/movie", r.URL.Path)
		testhelpers.Equals(t, "heat & dust", r.URL.Query().Get("query"))
		testhelpers.Equals(t, "2", r.URL.Query().Get("page"))
		return newResponse(http.StatusOK, `{"page":2,"results":[`+heatBody+`]}`), nil
	}))
	result, err := client.Search(t.Context(), "heat & dust", 2)
	testhelpers.Ok(t, err, "failed to search")
	testhelpers.Equals(t, 2, result.Page)
	testhelpers.Equals(t, 1, len(result.Movies))
	testhelpers.Equals(t, "Heat", result.Movies[0].Title)
}

// The search term is in the URL, which net/http and the retry client put into errors and logs.
func TestTMDBClient_Search_KeepsTermPrivate(t *testing.T) {
	t.Parallel()

	const term = `private "search" & term?`
	tests := map[string]struct {
		transport roundTripFunc
		// cancelAfter is when the user cancels the search, unless it is 0.
		cancelAfter time.Duration
		// wantErr and wantLog are what must be left. Without wantErr, the search succeeds.
		wantErr   []string
		wantErrIs error
		wantLog   []string
	}{
		"success": {
			transport: func(*http.Request) (*http.Response, error) { return newResponse(http.StatusOK, "{}"), nil },
			wantLog:   []string{"/search/movie"},
		},
		"no connection": {
			transport: func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") },
			wantErr:   []string{"/search/movie", "2 attempt(s)", "connection refused"},
			wantLog:   []string{"/search/movie", "connection refused", "remaining=4"},
		},
		"unavailable": {
			transport: func(*http.Request) (*http.Response, error) {
				return newResponse(http.StatusServiceUnavailable, tmdbErrorBody), nil
			},
			wantErr: []string{"status 503"},
			wantLog: []string{"/search/movie (status: 503)", "remaining=4"},
		},
		"nested URL error": {
			transport: func(r *http.Request) (*http.Response, error) {
				return nil, &url.Error{Op: "proxy", URL: r.URL.String(), Err: errors.New("proxy failed")}
			},
			wantErr: []string{"/search/movie", "proxy failed"},
			wantLog: []string{"/search/movie", "proxy failed"},
		},
		"invalid redirect": {
			transport: func(r *http.Request) (*http.Response, error) {
				res := newResponse(http.StatusFound, "")
				res.Header.Set("Location", ":"+r.URL.String())
				return res, nil
			},
			wantErr: []string{"failed to parse Location header"},
			wantLog: []string{"failed to parse Location header"},
		},
		"never answers": {
			transport: neverAnswer,
			wantErr:   []string{"/search/movie", "1 attempt(s)"},
			wantErrIs: context.DeadlineExceeded,
			wantLog:   []string{"/search/movie", "request failed"},
		},
		"canceled": {
			transport:   neverAnswer,
			cancelAfter: time.Second,
			wantErr:     []string{"/search/movie", "1 attempt(s)"},
			wantErrIs:   context.Canceled,
			wantLog:     []string{"/search/movie", "request failed"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
			log.Reset()
			client.SetTransport(tc.transport)
			service := partymgmt.NewMovieService(client, nil)
			logger := slog.New(slog.NewTextHandler(log, nil))
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelAfter > 0 {
					time.AfterFunc(tc.cancelAfter, cancel)
				}

				_, err := service.SearchMovies(ctx, logger, term)
				if tc.wantErr == nil {
					testhelpers.Ok(t, err, "failed to search")
					testhelpers.Equals(t, 1, strings.Count(log.String(), "level=INFO"))
					testhelpers.Assert(t, strings.Contains(log.String(), "count=0"), "expected the number of results in %s", log)
				} else if err == nil {
					t.Fatal("expected an error")
				}
				for _, want := range tc.wantErr {
					testhelpers.Assert(t, strings.Contains(err.Error(), want), "expected %q in error %q", want, err)
				}
				testhelpers.Assert(t, tc.wantErrIs == nil || errors.Is(err, tc.wantErrIs), "expected %v, got %v", tc.wantErrIs, err)
				for _, want := range tc.wantLog {
					testhelpers.Assert(t, strings.Contains(log.String(), want), "expected %q in log %s", want, log)
				}
				// Every way to escape the term keeps its words.
				for _, word := range []string{"private", "term"} {
					testhelpers.Assert(t, !strings.Contains(log.String(), word), "expected no search term in log %s", log)
					testhelpers.Assert(t, err == nil || !strings.Contains(err.Error(), word), "expected no search term in error %v", err)
				}
				assertNoTMDBKey(t, err, log)
			})
		})
	}
}

func TestTMDBClient_Search_RequestFails(t *testing.T) {
	t.Parallel()

	longBody := tmdbErrorBody + strings.Repeat(" rejected", 10_000)
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusNotImplemented} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
			client.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
				return newResponse(status, longBody), nil
			}))
			_, err := client.Search(t.Context(), "heat", 1)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), fmt.Sprint(status)) {
				t.Errorf("expected status %d in error %q", status, err)
			}
			if strings.Contains(err.Error(), "rejected") {
				t.Errorf("expected no response body in error of %d bytes: %.100q", len(err.Error()), err.Error())
			}
			if strings.Contains(log.String(), "rejected") {
				t.Errorf("expected no response body in log of %d bytes", log.Len())
			}
		})
	}
}

// The decoder quotes a number that does not fit its field in full.
func TestTMDBClient_Search_UnexpectedJSON(t *testing.T) {
	t.Parallel()

	number := strings.Repeat("9", 1000)
	tests := map[string]struct{ body, want string }{
		"not JSON":        {body: "<html>" + tmdbKey + "</html>", want: "invalid character"},
		"wrong type":      {body: `{"page":"` + tmdbKey + `"}`, want: "cannot unmarshal string into Go struct field SearchResults.page"},
		"number too long": {body: `{"page":` + number + `}`, want: "cannot unmarshal number into Go struct field SearchResults.page"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
			client.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
				return newResponse(http.StatusOK, tc.body), nil
			}))
			_, err := client.Search(t.Context(), "heat", 1)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expected %q in error %q", tc.want, err)
			}
			if strings.Contains(err.Error(), number) {
				t.Errorf("expected no number from the response in error %q", err)
			}
			assertNoTMDBKey(t, err, log)
		})
	}
}

func TestTMDBClient_GetMovie_Trailer(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		videos       http.HandlerFunc
		wantTrailer  string
		wantWarnings int
	}{
		"trailer": {
			videos:      respond(http.StatusOK, `{"results":[{"key":"clip","type":"Clip"},{"key":"heat","type":"Trailer"}]}`),
			wantTrailer: "https://www.youtube.com/watch?v=heat",
		},
		"no videos":     {videos: respond(http.StatusOK, `{"results":[]}`)},
		"not found":     {videos: respond(http.StatusNotFound, tmdbErrorBody), wantWarnings: 1},
		"bad key":       {videos: respond(http.StatusUnauthorized, tmdbErrorBody), wantWarnings: 1},
		"not JSON":      {videos: respond(http.StatusOK, "<html>"+tmdbKey+"</html>"), wantWarnings: 1},
		"request fails": {videos: redirectToSelf, wantWarnings: 1},
		"unavailable":   {videos: respond(http.StatusServiceUnavailable, tmdbErrorBody), wantWarnings: 1},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, respond(http.StatusOK, heatBody), tc.videos)
			start := time.Now()
			movie, err := client.GetMovie(t.Context(), 949)
			if err != nil {
				t.Fatalf("expected the movie, got error %q", err)
			}
			// The server cuts off responses after 10 seconds.
			if elapsed := time.Since(start); elapsed > 8*time.Second {
				t.Errorf("expected the movie in time for the response, took %s", elapsed)
			}
			testhelpers.Equals(t, "Heat", movie.Title)
			testhelpers.Equals(t, 949, movie.TMDBID)
			testhelpers.Equals(t, tc.wantTrailer, movie.TrailerURL)

			var warnings []string
			for line := range strings.Lines(log.String()) {
				if strings.Contains(line, "level=WARN") {
					warnings = append(warnings, line)
				}
			}
			if len(warnings) != tc.wantWarnings {
				t.Fatalf("expected %d warnings, got %q", tc.wantWarnings, warnings)
			}
			for _, warning := range warnings {
				if !strings.Contains(warning, "tmdb_id=949") || !strings.Contains(warning, "error=") {
					t.Errorf("expected the TMDB ID and the error in %q", warning)
				}
			}
			assertNoTMDBKey(t, nil, log)
		})
	}
}

func TestTMDBClient_GetTrailer(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		videos  http.HandlerFunc
		want    string
		wantErr string
	}{
		"trailer": {
			videos: respond(http.StatusOK, `{"results":[{"key":"clip","type":"Clip"},{"key":"heat","type":"Trailer"}]}`),
			want:   "https://www.youtube.com/watch?v=heat",
		},
		"only a clip": {videos: respond(http.StatusOK, `{"results":[{"key":"clip","type":"Clip"}]}`)},
		"no videos":   {videos: respond(http.StatusOK, `{"results":[]}`)},
		"bad key":     {videos: respond(http.StatusUnauthorized, tmdbErrorBody), wantErr: "status 401"},
		"not JSON":    {videos: respond(http.StatusOK, "<html>"+tmdbKey+"</html>"), wantErr: "invalid character"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, http.NotFound, tc.videos)
			got, err := client.GetTrailer(t.Context(), 949)
			testhelpers.Equals(t, tc.want, got)
			if tc.wantErr == "" {
				testhelpers.Ok(t, err, "failed to get trailer")
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "rejected") {
				t.Errorf("expected %q and no response body in error %v", tc.wantErr, err)
			}
			assertNoTMDBKey(t, err, log)
		})
	}
}

func TestTMDBClient_KeepsFailing(t *testing.T) {
	t.Parallel()

	calls := map[string]struct {
		do        func(ctx context.Context, client *partymgmt.TMDBClient) error
		timeLimit time.Duration
		// retryTime is how long the retries take that fit into timeLimit, if every attempt fails at once.
		retryTime time.Duration
	}{
		"movie": {
			do: func(ctx context.Context, client *partymgmt.TMDBClient) error {
				_, err := client.GetMovie(ctx, 949)
				return err
			},
			timeLimit: movieTimeLimit,
			retryTime: 3 * time.Second,
		},
		"search": {
			do: func(ctx context.Context, client *partymgmt.TMDBClient) error {
				_, err := client.Search(ctx, "heat", 1)
				return err
			},
			timeLimit: searchTimeLimit,
			retryTime: time.Second,
		},
		"trailer": {
			do: func(ctx context.Context, client *partymgmt.TMDBClient) error {
				_, err := client.GetTrailer(ctx, 949)
				return err
			},
			timeLimit: trailerTimeLimit,
		},
	}
	failures := map[string]struct {
		fail    roundTripFunc
		wantErr string
		// noAnswer means that the first attempt takes all the time.
		noAnswer bool
		// noRetry means that no retry fits, whatever the call.
		noRetry bool
	}{
		"unavailable": {
			fail: func(*http.Request) (*http.Response, error) {
				return newResponse(http.StatusServiceUnavailable, tmdbErrorBody), nil
			},
			wantErr: "status 503",
		},
		"no connection": {
			fail:    func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") },
			wantErr: "connection refused",
		},
		"never answers": {fail: neverAnswer, wantErr: context.DeadlineExceeded.Error(), noAnswer: true},
		"rate limited for a minute": {
			fail: func(*http.Request) (*http.Response, error) {
				res := newResponse(http.StatusTooManyRequests, tmdbErrorBody)
				res.Header.Set("Retry-After", "60")
				return res, nil
			},
			wantErr: "status 429",
			noRetry: true,
		},
	}
	for callName, call := range calls {
		for failureName, failure := range failures {
			t.Run(callName+" "+failureName, func(t *testing.T) {
				t.Parallel()

				client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
				var bodies []*closeRecorder
				client.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
					res, err := failure.fail(r)
					if res != nil {
						body := &closeRecorder{ReadCloser: res.Body}
						bodies = append(bodies, body)
						res.Body = body
					}
					return res, err
				}))
				synctest.Test(t, func(t *testing.T) {
					start := time.Now()
					err := call.do(t.Context(), client)
					if err == nil || !strings.Contains(err.Error(), failure.wantErr) {
						t.Errorf("expected %q in error %v", failure.wantErr, err)
					}
					if got := errors.Is(err, context.DeadlineExceeded); got != failure.noAnswer {
						t.Errorf("expected context.DeadlineExceeded: %t, got error %v", failure.noAnswer, err)
					}
					assertNoTMDBKey(t, err, log)
					wantTime := call.retryTime
					if failure.noAnswer {
						wantTime = call.timeLimit
					} else if failure.noRetry {
						wantTime = 0
					}
					testhelpers.Equals(t, wantTime, time.Since(start))
				})
				for i, body := range bodies {
					if !body.closed {
						t.Errorf("expected response body %d to be closed", i)
					}
				}
				// The caller logs the error.
				if strings.Contains(log.String(), "level=ERROR") {
					t.Errorf("expected no logged errors, got %s", log)
				}
				assertNoTMDBKey(t, nil, log)
			})
		}
	}
}

func TestTMDBClient_Search_RetryAfter(t *testing.T) {
	t.Parallel()

	client, _ := newTMDBTestClient(t, http.NotFound, http.NotFound)
	attempts := 0
	client.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts > 1 {
			return newResponse(http.StatusOK, `{"results":[`+heatBody+`]}`), nil
		}
		res := newResponse(http.StatusServiceUnavailable, tmdbErrorBody)
		res.Header.Set("Retry-After", "2")
		return res, nil
	}))
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		result, err := client.Search(t.Context(), "heat", 1)
		testhelpers.Ok(t, err, "expected the retry to succeed")
		testhelpers.Equals(t, 1, len(result.Movies))
		testhelpers.Equals(t, 2*time.Second, time.Since(start))
	})
}

// Without a wait between them, all retries fit into the time limit.
func TestTMDBClient_Search_RetriesUsedUp(t *testing.T) {
	t.Parallel()

	client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
	var bodies []*closeRecorder
	client.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		res := newResponse(http.StatusServiceUnavailable, tmdbErrorBody)
		res.Header.Set("Retry-After", "0")
		body := &closeRecorder{ReadCloser: res.Body}
		bodies = append(bodies, body)
		res.Body = body
		return res, nil
	}))
	synctest.Test(t, func(t *testing.T) {
		_, err := client.Search(t.Context(), "heat", 1)
		if err == nil || !strings.Contains(err.Error(), "status 503") {
			t.Errorf("expected the status in error %v", err)
		}
		assertNoTMDBKey(t, err, log)
	})
	testhelpers.Equals(t, 5, len(bodies))
	for i, body := range bodies {
		if !body.closed {
			t.Errorf("expected response body %d to be closed", i)
		}
	}
}

// The requests share the client, but each must count only its own attempts.
func TestTMDBClient_Search_ConcurrentRetries(t *testing.T) {
	t.Parallel()

	const searches = 5
	client, _ := newTMDBTestClient(t, http.NotFound, http.NotFound)
	var attempts atomic.Int32
	client.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return newResponse(http.StatusServiceUnavailable, tmdbErrorBody), nil
	}))
	synctest.Test(t, func(t *testing.T) {
		var wg sync.WaitGroup
		for range searches {
			wg.Go(func() {
				if _, err := client.Search(t.Context(), "heat", 1); err == nil {
					t.Error("expected an error")
				}
			})
		}
		wg.Wait()
	})
	testhelpers.Equals(t, int32(2*searches), attempts.Load())
}

func TestTMDBClient_CanceledByUser(t *testing.T) {
	t.Parallel()

	// Before any of the time limits.
	const canceledAfter = trailerTimeLimit / 2

	calls := map[string]func(ctx context.Context, client *partymgmt.TMDBClient) error{
		"movie": func(ctx context.Context, client *partymgmt.TMDBClient) error {
			_, err := client.GetMovie(ctx, 949)
			return err
		},
		"search": func(ctx context.Context, client *partymgmt.TMDBClient) error {
			_, err := client.Search(ctx, "heat", 1)
			return err
		},
		"trailer": func(ctx context.Context, client *partymgmt.TMDBClient) error {
			_, err := client.GetTrailer(ctx, 949)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
			client.SetTransport(roundTripFunc(neverAnswer))
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(canceledAfter, cancel)

				start := time.Now()
				err := call(ctx, client)
				if !errors.Is(err, context.Canceled) {
					t.Errorf("expected context.Canceled, got %v", err)
				}
				testhelpers.Equals(t, canceledAfter, time.Since(start))
			})
			testhelpers.Equals(t, 0, strings.Count(log.String(), "level=ERROR"))
		})
	}
}

// The videos request must not get its full time on top of a slow movie request.
func TestTMDBClient_GetMovie_LateMovieWithoutVideos(t *testing.T) {
	t.Parallel()

	client, log := newTMDBTestClient(t, http.NotFound, http.NotFound)
	client.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/videos") {
			return neverAnswer(r)
		}
		time.Sleep(movieTimeLimit - time.Second)
		return newResponse(http.StatusOK, heatBody), nil
	}))
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		movie, err := client.GetMovie(t.Context(), 949)
		if err != nil {
			t.Fatalf("expected the movie, got error %q", err)
		}
		testhelpers.Equals(t, movieTimeLimit, time.Since(start))
		testhelpers.Equals(t, "Heat", movie.Title)
		testhelpers.Equals(t, "", movie.TrailerURL)
	})
	testhelpers.Equals(t, 1, strings.Count(log.String(), "level=WARN"))
	testhelpers.Equals(t, 0, strings.Count(log.String(), "level=ERROR"))
}

func TestTMDBClient_GetMovie_CanceledDuringVideos(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, log := newTMDBTestClient(t, respond(http.StatusOK, heatBody), func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})

	movie, err := client.GetMovie(ctx, 949)
	if !errors.Is(err, context.Canceled) || movie != nil {
		t.Fatalf("expected only context.Canceled, got movie %+v and error %v", movie, err)
	}
	if strings.Contains(log.String(), "level=WARN") {
		t.Errorf("expected no warning, got %s", log)
	}
	assertNoTMDBKey(t, err, log)
}

// redirectToSelf makes the request fail without a response, which the client does not retry.
func redirectToSelf(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, r.URL.Path, http.StatusFound)
}

type roundTripFunc func(r *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

type closeRecorder struct {
	io.ReadCloser
	closed bool
}

func (r *closeRecorder) Close() error {
	r.closed = true
	return r.ReadCloser.Close()
}

// neverAnswer waits for the client to give up. It fails after a minute, so that a missing time limit fails the test.
func neverAnswer(r *http.Request) (*http.Response, error) {
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-time.After(time.Minute):
		return nil, errors.New("the client did not give up")
	}
}

func assertNoTMDBKey(t *testing.T, err error, log *bytes.Buffer) {
	t.Helper()

	if err != nil && strings.Contains(err.Error(), tmdbKey) {
		t.Errorf("expected no API key in error %q", err)
	}
	if strings.Contains(log.String(), tmdbKey) {
		t.Errorf("expected no API key in log %s", log)
	}
}

package partymgmt_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

const (
	tmdbKey = "secret-tmdb-key"
	// tmdbErrorBody repeats the key, so a test fails when the body ends up in an error or a log.
	tmdbErrorBody = `{"success":false,"status_code":7,"status_message":"rejected ` + tmdbKey + `"}`
	heatBody      = `{"id":949,"title":"Heat","poster_path":"/heat.jpg"}`
)

// newTMDBTestClient returns a client for a fake TMDB that answers movie 949 with the handlers, and the client's log.
func newTMDBTestClient(t *testing.T, movie, videos http.HandlerFunc) (*partymgmt.TMDBClient, *bytes.Buffer) {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /genre/movie/list", respond(http.StatusOK, `{"genres":[]}`))
	mux.HandleFunc("GET /movie/949", movie)
	mux.HandleFunc("GET /movie/949/videos", videos)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	log := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	client, err := partymgmt.NewTMDBClient(t.Context(), server.URL, tmdbKey, logger)
	testhelpers.Ok(t, err, "failed to create client")
	return client, log
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

// The client retries 429 and most 5xx statuses for 15 seconds, so the movie request only uses statuses it does not retry.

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

func assertNoTMDBKey(t *testing.T, err error, log *bytes.Buffer) {
	t.Helper()

	if err != nil && strings.Contains(err.Error(), tmdbKey) {
		t.Errorf("expected no API key in error %q", err)
	}
	if strings.Contains(log.String(), tmdbKey) {
		t.Errorf("expected no API key in log %s", log)
	}
}

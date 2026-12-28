package store_test

import (
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestCreateMovie_LongText(t *testing.T) {
	t.Parallel()

	tests := map[string]store.CreateMovieParams{
		"title":       {TMDBID: 1, Title: strings.Repeat("é", 101)},
		"poster URL":  {TMDBID: 2, PosterURL: "https://image.tmdb.org/t/p/w500/" + strings.Repeat("a", 100) + ".jpg"},
		"trailer URL": {TMDBID: 3, TrailerURL: "https://www.youtube.com/watch?v=" + strings.Repeat("a", 255)},
	}

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_create_movie_long_text_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewMoviesRepository(connPool)

	for name, params := range tests {
		t.Run(name, func(t *testing.T) {
			id, err := repo.CreateMovie(ctx, params)
			testhelpers.Ok(t, err, "failed to create movie")

			var got store.GetMovieResult
			err = repo.GetMovieByID(ctx, id, func(res *store.GetMovieResult) { got = *res })
			testhelpers.Ok(t, err, "failed to get movie")
			testhelpers.Equals(t, params.Title, got.Title)
			testhelpers.Equals(t, params.PosterURL, got.PosterURL)
			testhelpers.Equals(t, params.TrailerURL, got.TrailerURL)
		})
	}
}

func TestCreateMovie_ReleaseDate(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_create_movie_release_date_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewMoviesRepository(connPool)

	tests := map[string]struct {
		releaseDate string
		// want is the value of the column.
		want string
	}{
		"known":   {"1999-03-31", "1999-03-31 00:00:00"},
		"missing": {"", "null"},
	}

	tmdbID := 0
	for name, tc := range tests {
		tmdbID++
		t.Run(name, func(t *testing.T) {
			id, err := repo.CreateMovie(ctx, store.CreateMovieParams{Title: "The Matrix", ReleaseDate: tc.releaseDate, Genres: []string{}, TMDBID: tmdbID})
			testhelpers.Ok(t, err, "failed to create movie")

			var got string
			err = connPool.QueryRow(ctx, "select coalesce(release_date::text, 'null') from movies where id_movie = $1", id).Scan(&got)
			testhelpers.Ok(t, err, "failed to read release date")
			testhelpers.Equals(t, tc.want, got)
		})
	}
}

func TestGetMovie_NullDetails(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_get_movie_null_details_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewMoviesRepository(connPool)

	budget := 60000000
	complete := store.GetMovieResult{
		Title: "Heat", ReleaseDate: "1995-12-15", TrailerURL: "https://www.youtube.com/watch?v=heat", Runtime: 170, Genres: []string{"Crime"}, Budget: &budget,
	}
	tests := map[string]struct {
		// set is applied to a movie that has all details.
		set string
		// clear removes the same details from the expected result.
		clear func(*store.GetMovieResult)
	}{
		"complete":     {"title = title", func(*store.GetMovieResult) {}},
		"release date": {"release_date = null", func(res *store.GetMovieResult) { res.ReleaseDate = "" }},
		"trailer URL":  {"trailer_url = null", func(res *store.GetMovieResult) { res.TrailerURL = "" }},
		"runtime":      {"runtime = null", func(res *store.GetMovieResult) { res.Runtime = 0 }},
		"genres":       {"genres = null", func(res *store.GetMovieResult) { res.Genres = nil }},
		"budget":       {"budget = null", func(res *store.GetMovieResult) { res.Budget = nil }},
	}

	tmdbID := 0
	for name, tc := range tests {
		tmdbID++
		t.Run(name, func(t *testing.T) {
			id, err := repo.CreateMovie(ctx, store.CreateMovieParams{
				Title: complete.Title, ReleaseDate: complete.ReleaseDate, TrailerURL: complete.TrailerURL, Runtime: complete.Runtime, Genres: complete.Genres, Budget: budget, TMDBID: tmdbID,
			})
			testhelpers.Ok(t, err, "failed to create movie")
			_, err = connPool.Exec(ctx, "update movies set "+tc.set+" where id_movie = $1", id)
			testhelpers.Ok(t, err, "failed to set details")

			want := complete
			want.ID, want.TMDBID = id, tmdbID
			tc.clear(&want)

			var got store.GetMovieResult
			assign := func(res *store.GetMovieResult) { got = *res }
			testhelpers.Ok(t, repo.GetMovieByID(ctx, id, assign), "failed to get movie by ID")
			testhelpers.Equals(t, want, got)
			got = store.GetMovieResult{}
			testhelpers.Ok(t, repo.GetMovieByTMDBID(ctx, tmdbID, assign), "failed to get movie by TMDB ID")
			testhelpers.Equals(t, want, got)
		})
	}
}

func TestCreateMovie_KeepsExistingMovie(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	repo := store.NewMoviesRepository(testhelpers.SetupConnPool(ctx, t, "create_movie_keeps_existing_schema"))

	first, err := repo.CreateMovie(ctx, store.CreateMovieParams{Title: "Heat", Genres: []string{}, TMDBID: 949})
	testhelpers.Ok(t, err, "failed to create movie")
	second, err := repo.CreateMovie(ctx, store.CreateMovieParams{Title: "Other", Genres: []string{}, TMDBID: 949})
	testhelpers.Ok(t, err, "failed to create movie again")
	testhelpers.Equals(t, first, second)

	var title string
	err = repo.GetMovieByID(ctx, first, func(res *store.GetMovieResult) { title = res.Title })
	testhelpers.Ok(t, err, "failed to get movie")
	testhelpers.Equals(t, "Heat", title)
}

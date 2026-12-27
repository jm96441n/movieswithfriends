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
		"title":       {Title: strings.Repeat("é", 101)},
		"poster URL":  {PosterURL: "https://image.tmdb.org/t/p/w500/" + strings.Repeat("a", 100) + ".jpg"},
		"trailer URL": {TrailerURL: "https://www.youtube.com/watch?v=" + strings.Repeat("a", 255)},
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

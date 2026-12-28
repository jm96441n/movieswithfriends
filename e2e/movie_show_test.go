package e2e_test

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestMovieShow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	testConn, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(*testing.T){
		"testDetailsBesideOrBelowSynopsis": testDetailsBesideOrBelowSynopsis(ctx, testConn, page, port),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

func testDetailsBesideOrBelowSynopsis(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		movieID := helpers.SeedMovie(ctx, t, testConn, "Heat", 170)
		_, err := testConn.Exec(ctx, `UPDATE movies SET release_date = '1995-12-15', trailer_url = '', genres = '{}'`)
		helpers.Ok(t, err, "failed to complete the movie")
		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/movies/%d", appPort, movieID))
		helpers.Ok(t, err, "could not goto movie page")

		desktop := *page.ViewportSize() // A copy, because resizing changes the original
		defer func() {
			helpers.Ok(t, page.SetViewportSize(desktop.Width, desktop.Height), "could not restore the page size")
		}()

		card := func(heading string) *playwright.Rect {
			t.Helper()
			box, err := page.Locator(".card", playwright.PageLocatorOptions{
				Has: page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: heading, Exact: playwright.Bool(true)}),
			}).BoundingBox()
			helpers.Ok(t, err, "could not measure the %s card", heading)
			return box
		}
		same := func(a, b float64) bool { return math.Abs(a-b) < 1 }

		for _, width := range []int{390, 1280} {
			helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
			synopsis, details := card("Synopsis"), card("Details")
			if width < 992 {
				helpers.Assert(t, same(details.X, synopsis.X) && same(details.Width, synopsis.Width), "expected the details as wide as the synopsis at %dpx, got %+v and %+v", width, *details, *synopsis)
				gap := details.Y - synopsis.Y - synopsis.Height
				helpers.Assert(t, same(gap, 24), "expected the details 24px below the synopsis at %dpx, got %vpx", width, gap)
				continue
			}
			header, err := page.Locator("#movie-header .row").BoundingBox()
			helpers.Ok(t, err, "could not measure the header")
			helpers.Assert(t, same(details.Y, synopsis.Y) && same(details.X-synopsis.X-synopsis.Width, 24), "expected the details beside the synopsis at %dpx, got %+v and %+v", width, *details, *synopsis)
			// Rows stick out of the content by half a gutter on both sides.
			helpers.Assert(t, same(synopsis.X, header.X+12) && same(details.X+details.Width, header.X+header.Width-12), "expected the cards to fill the content at %dpx, got %+v and %+v", width, *details, *synopsis)
		}
	}
}

package e2e_test

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestVendoredAssetsAreSelfHosted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	testConn, page, port := helpers.SetupSuite(ctx, t)

	const (
		// Our own pictures for the home page, which are kept in a storage bucket.
		homePictures = "pub-8e93d35d7c4548e4ad0b2c3e9bf81579.r2.dev"
		// Stands in for the photos of the people quoted on the home page.
		placeholders = "placehold.co"
		// Movie posters stay on TMDB, and we save only their address.
		tmdbPosters = "image.tmdb.org"
	)

	var (
		mu sync.Mutex
		// The hosts that the open page may load images from. Nothing else may be remote.
		imageHosts []string
		problems   []string
		// Failed requests that are not a problem by themselves, but can explain why the test failed.
		otherFailures []string
	)
	origin := fmt.Sprintf("http://localhost:%s/", port)
	isAllowedImage := func(req playwright.Request) bool {
		u, err := url.Parse(req.URL())
		return err == nil && req.ResourceType() == "image" && u.Scheme == "https" && slices.Contains(imageHosts, u.Host)
	}
	page.OnRequest(func(req playwright.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(req.URL(), origin) && !isAllowedImage(req) {
			problems = append(problems, fmt.Sprintf("external %s %s", req.ResourceType(), req.URL()))
		}
	})
	page.OnRequestFailed(func(req playwright.Request) {
		mu.Lock()
		defer mu.Unlock()
		failure := fmt.Sprintf("failed %s (%v) %s", req.ResourceType(), req.Failure(), req.URL())
		// Remote requests were checked when they started. Our pages and htmx requests are not assets, and chromium aborts
		// them when the next page opens or the host's network changes (see proxyAssetRequests).
		if strings.HasPrefix(req.URL(), origin+"dist/") {
			problems = append(problems, failure)
		} else {
			otherFailures = append(otherFailures, failure)
		}
	})
	page.OnResponse(func(resp playwright.Response) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(resp.URL(), origin) && resp.Status() >= 400 {
			problems = append(problems, fmt.Sprintf("status %d %s %s", resp.Status(), resp.Request().ResourceType(), resp.URL()))
		}
	})

	// Logged for every failure, because a request that failed is the likely cause.
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if t.Failed() {
			t.Logf("asset problems:\n%s\nother failed requests:\n%s", strings.Join(problems, "\n"), strings.Join(otherFailures, "\n"))
		}
	})

	// Skip the remote pictures, so that waiting for a page to load does not depend on them.
	err := page.Route(regexp.MustCompile(`^https://`), func(route playwright.Route) {
		if route.Request().ResourceType() == "image" {
			_ = route.Abort()
			return
		}
		_ = route.Fallback()
	})
	helpers.Ok(t, err, "could not route remote pictures")

	visit := func(path string, allowedImageHosts ...string) {
		t.Helper()
		mu.Lock()
		imageHosts = allowedImageHosts
		mu.Unlock()
		// This also waits for the page's images.
		_, err := page.Goto(origin + path)
		helpers.Ok(t, err, "could not goto /%s", path)
		_, err = page.Evaluate(`async () => { await document.fonts.ready }`)
		helpers.Ok(t, err, "could not wait for the fonts of /%s", path)
		// These contact another host without making a request that OnRequest sees.
		hints, err := page.Locator("link[rel~=preconnect], link[rel~=dns-prefetch]").Count()
		helpers.Ok(t, err, "could not count the connection hints of /%s", path)
		helpers.Assert(t, hints == 0, "expected no connection hints on /%s, got %d", path, hints)
	}

	visit("login")

	// Each text needs a different font file.
	for _, tt := range []struct{ font, text string }{
		{`900 1em "Font Awesome 6 Free"`, "\uf06e"},
		{`400 1em "Font Awesome 6 Free"`, "\uf06e"},
		{`400 1em "Bebas Neue"`, "Amélie"},
		{`400 1em "Bebas Neue"`, "Łő"},
		{`400 1em "Inter"`, "Amélie"},
		{`700 1em "Inter"`, "Łő"},
		{`400 1em "Inter"`, "Фильм"},
	} {
		loaded, err := page.Evaluate(`async ([font, text]) => {
			const faces = await document.fonts.load(font, text)
			return faces.length > 0 && faces.every((face) => face.status === 'loaded')
		}`, []any{tt.font, tt.text})
		helpers.Ok(t, err, "could not load the font %s for %q", tt.font, tt.text)
		helpers.Assert(t, loaded == true, "font %s did not load for %q", tt.font, tt.text)
	}

	version, err := page.Evaluate(`() => window.htmx?.version`)
	helpers.Ok(t, err, "could not read the htmx version")
	helpers.Equals(t, "1.9.9", version)

	// The dropdown needs Bootstrap and Popper.
	helpers.Ok(t, page.Locator("#user-nav-dropdown-btn").Click(), "could not open user menu")
	helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator("#user-dropdown .dropdown-menu")).ToBeVisible(), "user menu did not open")

	visit("", homePictures, placeholders)

	// Signed in as the owner of a party with a watched, a selected and an unwatched movie, so that each list has one. The
	// selected movie has every detail that the pages show only when it is known.
	account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
	_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{
		NumMembers: 1, NumMovies: 3, NumWatchedMovies: 1, MovieRuntime: 90, CurrentAccount: account, CurrentUserOwns: true,
	})
	var movieID int
	err = testConn.QueryRow(ctx, `UPDATE party_movies SET watch_status = 'selected'
		WHERE id_party = $1 AND id_movie = (SELECT max(id_movie) FROM party_movies WHERE id_party = $1 AND watch_status = 'unwatched')
		RETURNING id_movie`, partyID).Scan(&movieID)
	helpers.Ok(t, err, "could not select a movie")
	const (
		poster  = "https://" + tmdbPosters + "/t/p/w500/poster.jpg"
		trailer = "https://www.youtube.com/watch?v=trailer"
	)
	_, err = testConn.Exec(ctx, `UPDATE movies SET poster_url = $1, trailer_url = $2, release_date = '2003-11-07', genres = '{Comedy}'
		WHERE id_movie = $3`, poster, trailer, movieID)
	helpers.Ok(t, err, "could not set the movie details")
	helpers.LoginAs(t, page, account)

	for _, tt := range []struct{ path, signedInOnly string }{
		{fmt.Sprintf("parties/%d", partyID), "#inviteModal"},
		{fmt.Sprintf("movies/%d", movieID), "[hx-get$='/modal?type=id']"},
	} {
		visit(tt.path, tmdbPosters)
		for _, selector := range []string{tt.signedInOnly, "img[src='" + poster + "']", "a[href='" + trailer + "']"} {
			err := playwright.NewPlaywrightAssertions().Locator(page.Locator(selector)).ToHaveCount(1)
			helpers.Ok(t, err, "expected %s on /%s", selector, tt.path)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	helpers.Assert(t, len(problems) == 0, "expected every asset to load from %s, apart from the allowed images", origin)
}

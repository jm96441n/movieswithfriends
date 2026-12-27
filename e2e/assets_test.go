package e2e_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestVendoredAssetsAreSelfHosted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, page, port := helpers.SetupSuite(ctx, t)

	var (
		mu       sync.Mutex
		problems []string
	)
	origin := fmt.Sprintf("http://localhost:%s/", port)
	// Movie posters and the home page pictures are remote, so images are left out.
	report := func(req playwright.Request, format string, args ...any) {
		if req.ResourceType() == "image" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		problems = append(problems, fmt.Sprintf(format, args...)+" "+req.URL())
	}
	page.OnRequest(func(req playwright.Request) {
		if !strings.HasPrefix(req.URL(), origin) {
			report(req, "external %s", req.ResourceType())
		}
	})
	page.OnRequestFailed(func(req playwright.Request) {
		report(req, "failed %s (%v)", req.ResourceType(), req.Failure())
	})
	page.OnResponse(func(resp playwright.Response) {
		if resp.Status() >= 400 {
			report(resp.Request(), "status %d", resp.Status())
		}
	})

	// Logged for every failure, because a request that failed is the likely cause.
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if t.Failed() {
			t.Logf("asset problems:\n%s", strings.Join(problems, "\n"))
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

	_, err = page.Goto(origin + "login")
	helpers.Ok(t, err, "could not goto login page")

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

	hints, err := page.Locator("link[rel~=preconnect], link[rel~=dns-prefetch]").Count()
	helpers.Ok(t, err, "could not count the connection hints")
	helpers.Equals(t, 0, hints)

	_, err = page.Goto(origin)
	helpers.Ok(t, err, "could not goto home page")
	_, err = page.Evaluate(`async () => { await document.fonts.ready }`)
	helpers.Ok(t, err, "could not wait for the home page fonts")

	mu.Lock()
	defer mu.Unlock()
	helpers.Assert(t, len(problems) == 0, "expected every asset to load from %s", origin)
}

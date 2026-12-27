package e2e_test

import (
	"context"
	"fmt"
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
		requests []string
		failures []string
	)
	origin := fmt.Sprintf("http://localhost:%s/", port)
	page.OnResponse(func(resp playwright.Response) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, resp.URL())
		if strings.HasPrefix(resp.URL(), origin) && resp.Status() >= 400 {
			failures = append(failures, fmt.Sprintf("%d %s", resp.Status(), resp.URL()))
		}
	})

	_, err := page.Goto(origin + "login")
	helpers.Ok(t, err, "could not goto login page")

	// The login page uses both the solid and the regular style.
	for _, weight := range []int{900, 400} {
		loaded, err := page.Evaluate(`async (weight) => {
			const faces = await document.fonts.load(weight + ' 1em "Font Awesome 6 Free"', '\uf06e')
			return faces.length > 0 && faces.every((face) => face.status === 'loaded')
		}`, weight)
		helpers.Ok(t, err, "could not load the Font Awesome font with weight %d", weight)
		helpers.Assert(t, loaded == true, "Font Awesome font with weight %d did not load", weight)
	}

	// The dropdown needs Bootstrap and Popper.
	helpers.Ok(t, page.Locator("#user-nav-dropdown-btn").Click(), "could not open user menu")
	helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator("#user-dropdown .dropdown-menu")).ToBeVisible(), "user menu did not open")

	mu.Lock()
	defer mu.Unlock()
	helpers.Assert(t, len(failures) == 0, "assets failed to load: %v", failures)
	for _, url := range requests {
		for _, cdn := range []string{"jsdelivr.net", "fontawesome.com"} {
			helpers.Assert(t, !strings.Contains(url, cdn), "expected no request to %s, got %s", cdn, url)
		}
	}
}

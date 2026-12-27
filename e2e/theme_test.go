package e2e_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestTheme(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, page, port := helpers.SetupSuite(ctx, t)
	url := fmt.Sprintf("http://localhost:%s/login", port)

	// Records the theme at the moment the body appears, which is before anything can be painted.
	err := page.AddInitScript(playwright.Script{Content: playwright.String(`
		new MutationObserver((_, observer) => {
			if (document.body) {
				window.themeBeforePaint = document.documentElement.dataset.bsTheme
				observer.disconnect()
			}
		}).observe(document, { childList: true, subtree: true })
	`)})
	helpers.Ok(t, err, "could not add init script")

	asserter := playwright.NewPlaywrightAssertions()
	toggle := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Dark mode"})

	expectTheme := func(t *testing.T, theme string) {
		t.Helper()
		helpers.Ok(t, asserter.Locator(page.Locator("html")).ToHaveAttribute("data-bs-theme", theme), "expected the %s theme", theme)
		helpers.Ok(t, asserter.Locator(toggle).ToHaveAttribute("aria-pressed", fmt.Sprint(theme == "dark")), "toggle does not reflect the %s theme", theme)
	}
	expectThemeBeforePaint := func(t *testing.T, theme string) {
		t.Helper()
		got, err := page.Evaluate("window.themeBeforePaint")
		helpers.Ok(t, err, "could not read the initial theme")
		helpers.Assert(t, got == theme, "expected the page to start in the %s theme, got %v", theme, got)
	}
	setSystem := func(t *testing.T, scheme *playwright.ColorScheme) {
		t.Helper()
		helpers.Ok(t, page.EmulateMedia(playwright.PageEmulateMediaOptions{ColorScheme: scheme}), "could not emulate color scheme")
	}

	// Without a choice the system preference is followed, also when it changes.
	setSystem(t, playwright.ColorSchemeDark)
	_, err = page.Goto(url)
	helpers.Ok(t, err, "could not goto login page")
	expectThemeBeforePaint(t, "dark")
	expectTheme(t, "dark")
	setSystem(t, playwright.ColorSchemeLight)
	expectTheme(t, "light")

	// The toggle works from the keyboard, and on a phone.
	helpers.Ok(t, page.SetViewportSize(390, 844), "could not resize page")
	helpers.Ok(t, asserter.Locator(toggle).ToBeVisible(), "expected the toggle to be visible on a phone")
	helpers.Ok(t, toggle.Focus(), "could not focus the toggle")
	helpers.Ok(t, page.Keyboard().Press("Enter"), "could not press Enter")
	expectTheme(t, "dark")

	// The choice wins over the system preference on the next page load.
	_, err = page.Reload()
	helpers.Ok(t, err, "could not reload")
	expectThemeBeforePaint(t, "dark")
	expectTheme(t, "dark")

	helpers.Ok(t, toggle.Click(), "could not click the toggle")
	expectTheme(t, "light")
	setSystem(t, playwright.ColorSchemeDark)
	_, err = page.Reload()
	helpers.Ok(t, err, "could not reload")
	expectThemeBeforePaint(t, "light")
	expectTheme(t, "light")
}

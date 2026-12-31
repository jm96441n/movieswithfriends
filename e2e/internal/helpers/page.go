package helpers

import (
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"

	"github.com/gorilla/securecookie"
	"github.com/mxschmitt/playwright-go"
)

func WaitForInput(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("tcp", ":0")
	Ok(t, err, "could not start listener")

	mux := http.NewServeMux()
	port := listener.Addr().(*net.TCPAddr).Port
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("input received\n"))
		listener.Close()
		t.Log("input received, continuing test")
	})

	t.Logf("Waiting for input on http://localhost:%d", port)
	if err := http.Serve(listener, mux); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}

func LoginAs(t *testing.T, page playwright.Page, info TestAccountInfo) {
	t.Helper()
	sessionKey := os.Getenv("SESSION_KEY")
	codecs := securecookie.CodecsFromPairs([]byte(sessionKey))
	value, err := securecookie.EncodeMulti("moviesWithFriendsCookie", map[interface{}]interface{}{
		"sessionID":      rand.Text(),
		"accountID":      info.AccountID,
		"sessionVersion": info.SessionVersion,
		"profileID":      info.ProfileID,
		"fullName":       info.FirstName + " " + info.LastName,
		"email":          info.Email,
	}, codecs...)

	Ok(t, err, "could not encode cookie")

	page.Context().AddCookies([]playwright.OptionalCookie{
		{
			Name:     "moviesWithFriendsCookie",
			Domain:   playwright.String("localhost"),
			Value:    value,
			Path:     playwright.String("/"),
			SameSite: playwright.SameSiteAttributeLax,
			HttpOnly: playwright.Bool(true),
			Secure:   playwright.Bool(true),
		},
	})
}

type FormField struct {
	Label string
	Value string
}

func FillInField(t *testing.T, ff FormField, page playwright.Page, options ...playwright.PageGetByLabelOptions) {
	t.Helper()
	// Labels match by substring, so "Password" also finds the "Show password" button
	field := page.GetByLabel(ff.Label, options...).And(page.Locator("input, select, textarea"))

	Assert(t, field != nil, "could not find field labeled by %q", ff.Label)

	err := field.Fill(ff.Value)
	Ok(t, err, "could not fill %s", ff.Label)
}

// ShowPasswordButton finds the button by the name that screen readers announce.
func ShowPasswordButton(page playwright.Page) playwright.Locator {
	return page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Show password", Exact: playwright.Bool(true)})
}

// ExpectPasswordShown checks that the button's announced state, its icon and the password field agree.
func ExpectPasswordShown(t *testing.T, page playwright.Page, shown bool) {
	t.Helper()
	inputType, icon := "password", "far fa-eye"
	if shown {
		inputType, icon = "text", "far fa-eye-slash"
	}

	checker := playwright.NewPlaywrightAssertions()
	button := ShowPasswordButton(page)
	Ok(t, checker.Locator(button).ToHaveAttribute("aria-pressed", strconv.FormatBool(shown)), "unexpected state of the show password button")
	Ok(t, checker.Locator(button.Locator("i")).ToHaveClass(icon), "unexpected icon")
	Ok(t, checker.Locator(page.Locator("#password")).ToHaveAttribute("type", inputType), "unexpected type of the password field")
}

// CheckShowPasswordButton uses the button of the open page with the mouse and the keyboard.
func CheckShowPasswordButton(t *testing.T, page playwright.Page) {
	t.Helper()
	button := ShowPasswordButton(page)
	checker := playwright.NewPlaywrightAssertions()
	url := page.URL()

	Ok(t, checker.Locator(button).ToHaveAttribute("type", "button"), "expected a named button that does not submit the form")
	ExpectPasswordShown(t, page, false)

	Ok(t, button.Click(), "could not click the show password button")
	ExpectPasswordShown(t, page, true)

	// From the field, Tab leads to the button, which keeps the focus while it is used
	Ok(t, page.Locator("#password").Focus(), "could not focus the password field")
	Ok(t, page.Keyboard().Press("Tab"), "could not press Tab")
	for _, press := range []struct {
		key   string
		shown bool
	}{{"Enter", false}, {"Space", true}} {
		Ok(t, checker.Locator(button).ToBeFocused(), "expected the show password button to be focused")
		Ok(t, page.Keyboard().Press(press.key), "could not press %s", press.key)
		ExpectPasswordShown(t, page, press.shown)
	}
	Ok(t, checker.Locator(button).ToBeFocused(), "expected the show password button to stay focused")
	Equals(t, url, page.URL())
}

// ExpectPasswordGroupCorners checks the corners of the password field and its button. The message is the last element of
// the group, even while it is hidden.
func ExpectPasswordGroupCorners(t *testing.T, page playwright.Page) {
	t.Helper()
	ExpectGroupCorners(t, page.Locator("#password"), page.Locator("#togglePassword"))
}

// ExpectGroupCorners checks that the field joins the button, which ends the group with rounded corners.
func ExpectGroupCorners(t *testing.T, field, button playwright.Locator) {
	t.Helper()
	checker := playwright.NewPlaywrightAssertions()
	Ok(t, checker.Locator(button).Not().ToHaveCSS("border-top-right-radius", "0px"), "expected the button to be rounded")
	Ok(t, checker.Locator(field).ToHaveCSS("border-top-right-radius", "0px"), "expected the field to join the button")
}

func LocatorHasText(t *testing.T, page playwright.Page, pageAssertions playwright.PlaywrightAssertions, locator string, text string) {
	node := page.Locator(locator)
	Assert(t, node != nil, "could not get element at: %q", locator)

	err := pageAssertions.Locator(node).ToHaveText(text)
	Ok(t, err, "expected node %q to have text %q, got %v", locator, text, err)
}

func InfoFlashMessageShouldBe(t *testing.T, page playwright.Page, pageAssertions playwright.PlaywrightAssertions, message string) {
	t.Helper()
	locator := page.Locator(".alert-primary")

	Assert(t, locator != nil, "could not find info flash message")

	Ok(t, pageAssertions.Locator(locator).ToHaveText(message), "expected info flash message to be %q", message)
}

// ExpectHtmxSettled waits until htmx has made new content work. Only call it once the new content is on the page: htmx
// adds the class together with the content, and removes it when it makes the buttons work and moves the focus.
func ExpectHtmxSettled(t *testing.T, page playwright.Page) {
	t.Helper()
	Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator(".htmx-added")).ToHaveCount(0), "expected htmx to finish")
}

// ExpectFieldInView checks that the top and bottom bars of a phone do not cover the field, its label or its message.
func ExpectFieldInView(t *testing.T, page playwright.Page, id string) {
	t.Helper()

	_, err := page.WaitForFunction(`(id) => {
		const box = (selector) => document.querySelector(selector).getBoundingClientRect()
		return box(`+"`label[for=${id}]`"+`).top >= box('nav.sticky-top').bottom &&
			box(`+"`#${id}Feedback`"+`).bottom <= box('nav.fixed-bottom').top
	}`, id, playwright.PageWaitForFunctionOptions{Timeout: playwright.Float(5000)})
	Ok(t, err, "expected the label, field and message of %s to be between the top bar and the bottom bar", id)
}

// ExpectNoFocus checks that loading the page has not moved the focus.
func ExpectNoFocus(t *testing.T, page playwright.Page) {
	t.Helper()

	Ok(t, page.WaitForLoadState(playwright.PageWaitForLoadStateOptions{State: playwright.LoadStateDomcontentloaded}), "page did not load")
	Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator("body")).ToBeFocused(), "expected the focus at the start of the page")
}

// UsePhoneSize gives the page the width of a phone and the given height until the test ends.
func UsePhoneSize(t *testing.T, page playwright.Page, height int) {
	t.Helper()

	desktop := *page.ViewportSize() // A copy, because resizing changes the original
	t.Cleanup(func() {
		Ok(t, page.SetViewportSize(desktop.Width, desktop.Height), "could not restore the page size")
	})
	Ok(t, page.SetViewportSize(390, height), "could not resize page")
}

package helpers

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mxschmitt/playwright-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

var Headless bool

func Setup(ctx context.Context, t *testing.T, testConn *pgxpool.Pool, page playwright.Page) {
	t.Helper()
	// Separate cleanups, which run from last to first, because a failed one stops only itself. The next test would fail too
	// if it found the data or cookies of this one.
	t.Cleanup(func() {
		Ok(t, page.Context().ClearCookies(), "failed to clear browser cookies")
	})
	t.Cleanup(func() {
		cleanupAndResetDB(ctx, t, testConn)
	})
	t.Cleanup(func() {
		// Leave the page first: once the account is gone, its pending htmx requests would open the login page, which
		// interrupts the navigation of the next test.
		_, err := page.Goto("about:blank")
		if err != nil && strings.Contains(err.Error(), `interrupted by another navigation to "chrome-error:`) {
			// The error page of a navigation that has just failed came first, but the blank page still follows it.
			err = page.WaitForURL("about:blank", playwright.PageWaitForURLOptions{Timeout: playwright.Float(5000)})
		}
		Ok(t, err, "could not leave the page")
	})
}

func SetupSuite(ctx context.Context, t *testing.T) (*pgxpool.Pool, playwright.Page, string) {
	t.Helper()
	dbCtr := SetupDBContainer(ctx, t)
	appCtr := SetupAppContainer(ctx, t, dbCtr)

	pw, err := playwright.Run()
	Ok(t, err, "could not start playwright")
	t.Cleanup(func() {
		Ok(t, pw.Stop(), "could not stop playwright")
	})

	browser, err := pw.Chromium.Launch(playwright.BrowserTypeLaunchOptions{
		Headless: playwright.Bool(Headless),
	})
	Ok(t, err, "could not launch browser")
	t.Cleanup(func() {
		Ok(t, browser.Close(), "could not close browser")
	})

	port, err := appCtr.MappedPort(ctx, "4000")
	Ok(t, err, "could not get port mapping")

	page, err := browser.NewPage()
	Ok(t, err, "could not create page")
	proxyAssetRequests(t, page)

	connPool := SetupDBConnPool(ctx, t, dbCtr)

	return connPool, retryingPage{page}, port.Port()
}

// NewIsolatedPage opens a page that shares no cookies with the given one, like a second browser.
func NewIsolatedPage(t *testing.T, page playwright.Page) playwright.Page {
	t.Helper()

	browserCtx, err := page.Context().Browser().NewContext()
	Ok(t, err, "could not create browser context")
	t.Cleanup(func() {
		Ok(t, browserCtx.Close(), "could not close browser context")
	})

	isolated, err := browserCtx.NewPage()
	Ok(t, err, "could not create page")
	proxyAssetRequests(t, isolated)

	return retryingPage{isolated}
}

// retryingPage repeats a Goto once if chromium aborted it because the host's network interfaces changed (see
// proxyAssetRequests). That is safe, because a Goto sends only GET requests. Clicks, Reload and GoBack are not repeated,
// because they can send a form or depend on the history.
type retryingPage struct {
	playwright.Page
}

func (p retryingPage) Goto(url string, options ...playwright.PageGotoOptions) (playwright.Response, error) {
	resp, err := p.Page.Goto(url, options...)
	if err == nil || !strings.Contains(err.Error(), "net::ERR_NETWORK_CHANGED") {
		return resp, err
	}
	fmt.Printf("opening %s again after: %v\n", url, err)
	// Chromium opens its error page after reporting the error, which would interrupt the next attempt.
	waitErr := p.WaitForURL("chrome-error://chromewebdata/", playwright.PageWaitForURLOptions{Timeout: playwright.Float(5000)})
	if waitErr != nil {
		return nil, errors.Join(err, waitErr)
	}
	return p.Page.Goto(url, options...)
}

// proxyAssetRequests fetches remote images and our own static files through the playwright driver rather than chromium.
// Containers starting and stopping in parallel tests change the host's network interfaces, which makes chromium abort
// requests that still wait for a connection, even to localhost, with ERR_NETWORK_CHANGED and leaves the page without
// bootstrap or htmx.
func proxyAssetRequests(t *testing.T, page playwright.Page) {
	t.Helper()

	assets := regexp.MustCompile(`^(https://|http://localhost:\d+/dist/)`)
	err := page.Context().Route(assets, func(route playwright.Route) {
		var opts playwright.RouteFetchOptions
		if !strings.HasPrefix(route.Request().URL(), "https://") {
			// Leave redirects of our own files to chromium, so that tests see where they lead.
			opts.MaxRedirects = playwright.Int(0)
		}
		resp, err := route.Fetch(opts)
		if err != nil {
			_ = route.Abort()
			return
		}
		_ = route.Fulfill(playwright.RouteFulfillOptions{Response: resp})
	})
	Ok(t, err, "could not route asset requests")
}

func SetupDBConnPool(ctx context.Context, t *testing.T, ctr *postgres.PostgresContainer) *pgxpool.Pool {
	t.Helper()

	connString, err := ctr.ConnectionString(ctx, "sslmode=disable")
	Ok(t, err, "failed to get connection string for container")

	connPool, err := pgxpool.New(ctx, connString)
	Ok(t, err, "failed to create connection pool")

	t.Cleanup(func() {
		connPool.Close()
	})

	return connPool
}

func cleanupAndResetDB(ctx context.Context, t *testing.T, testConn *pgxpool.Pool) {
	t.Helper()
	// this truncats all tables, using the snapshot restore functionality from testcontainers was causing connection drop errors between tests
	_, err := testConn.Exec(ctx, `DO $$ 
DECLARE 
    r RECORD;
BEGIN
    -- Disable foreign key checks temporarily
    SET CONSTRAINTS ALL DEFERRED;
    
    FOR r IN (SELECT tablename FROM pg_tables WHERE schemaname = 'public') LOOP
        EXECUTE 'TRUNCATE TABLE ' || quote_ident(r.tablename) || ' CASCADE';
    END LOOP;
END $$;`)
	Ok(t, err, "failed to truncate test db")
}

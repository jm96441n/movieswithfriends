package helpers

import (
	"context"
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
	t.Cleanup(func() {
		// Leave the page first: once the account is gone, its pending htmx requests would open the login page, which
		// interrupts the navigation of the next test.
		_, err := page.Goto("about:blank")
		Ok(t, err, "could not leave the page")
		cleanupAndResetDB(ctx, t, testConn)
		Ok(t, page.Context().ClearCookies(), "faild to clear browser cookies")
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

	return connPool, page, port.Port()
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

	return isolated
}

// proxyAssetRequests fetches remote images and our own static files through the playwright driver rather than chromium.
// Containers starting and stopping in parallel tests change the host's network interfaces, which makes chromium abort
// in-flight requests, even those to localhost, with ERR_NETWORK_CHANGED and leaves the page without bootstrap or htmx.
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

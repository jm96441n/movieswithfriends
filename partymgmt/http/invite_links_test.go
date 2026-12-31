package http_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"golang.org/x/crypto/bcrypt"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	iamstore "github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmthttp "github.com/jm96441n/movieswithfriends/partymgmt/http"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

const testPassword = "1Password"

// signupTelemetry also supports counting signups.
type signupTelemetry struct{ countingTelemetry }

func (*signupTelemetry) IncreaseUserRegisteredCounter(context.Context, *slog.Logger) {}

// syncBuffer is a buffer for the log of a server.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// fullApp serves the routes of both domains with real sessions, and records its log and spans like in production.
type fullApp struct {
	url       string
	connPool  *pgxpool.Pool
	log       *syncBuffer
	spans     *tracetest.InMemoryExporter
	telemetry *signupTelemetry
}

func newFullApp(t *testing.T, schema string) *fullApp {
	t.Helper()

	app := &fullApp{log: &syncBuffer{}, spans: tracetest.NewInMemoryExporter(), telemetry: &signupTelemetry{}}
	logger := slog.New(slog.NewJSONHandler(app.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(app.spans))

	poolConfig := testhelpers.SetupConnPool(t.Context(), t, schema).Config()
	poolConfig.ConnConfig.Tracer = otelpgx.NewTracer(otelpgx.WithTracerProvider(tracerProvider))
	connPool, err := pgxpool.NewWithConfig(t.Context(), poolConfig)
	testhelpers.Ok(t, err, "failed to create pool")
	t.Cleanup(connPool.Close)
	app.connPool = connPool

	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)
	flash := web.NewFlashMessager(logger, cookieStore)
	loader, err := web.NewLoader(fstest.MapFS{"manifest.json": {Data: []byte("{}")}}, "manifest.json")
	testhelpers.Ok(t, err, "failed to create asset loader")
	renderer, err := web.NewRenderer(logger, accessor, loader)
	testhelpers.Ok(t, err, "failed to create renderer")
	baseData := web.NewBaseTemplateDataFactory(accessor)

	profileRepo := iamstore.NewProfileRepository(connPool)
	invitationsRepo := store.NewInvitationsRepository(connPool)
	partyRepo := store.NewPartyRepository(connPool)
	auth := &identityaccess.Authenticator{ProfileRepository: profileRepo}
	profileSvc := identityaccess.NewProfileService(profileRepo, invitationsRepo, auth)
	sessionStore := identityaccesshttp.NewSessionStore(accessor, auth, logger)

	iamHandlers := identityaccesshttp.NewHandlers(renderer, flash, sessionStore, baseData, profileSvc, nil, auth, app.telemetry, logger)
	// Hashing with the race detector on a busy machine can take longer than the real limit.
	iamHandlers.SignUpTimeout = time.Minute

	routes := web.Routes(logger, fstest.MapFS{},
		identityaccesshttp.NewAuthMiddlewares(logger, sessionStore, auth, renderer, profileSvc, flash),
		iamHandlers,
		partymgmthttp.NewHandlers(partymgmthttp.Config{
			Renderer:             renderer,
			Logger:               logger,
			FlashMessager:        flash,
			SessionStore:         sessionStore,
			NewBaseTemplateData:  baseData,
			PartyService:         partymgmt.NewPartyService(partyRepo),
			WatcherService:       partymgmt.NewWatcherService(store.NewWatcherRepository(connPool)),
			InvitationsService:   partymgmt.NewInvitationsService(invitationsRepo),
			NotificationsService: partymgmt.NewNotificationsService(store.NewNotificationsRepository(connPool)),
			PartiesRepository:    partyRepo,
			Telemetry:            app.telemetry,
		}),
	)
	server := httptest.NewServer(otelhttp.NewHandler(routes, "app", otelhttp.WithTracerProvider(tracerProvider), otelhttp.WithRouteTracking(), web.WithoutPrivateDataInSpan()))
	t.Cleanup(server.Close)
	app.url = server.URL
	return app
}

// browser keeps cookies like a real one, but does not follow redirects.
type browser struct {
	app    *fullApp
	client *http.Client
}

func (a *fullApp) newBrowser(t *testing.T) *browser {
	t.Helper()

	jar, err := cookiejar.New(nil)
	testhelpers.Ok(t, err, "failed to create cookie jar")
	return &browser{app: a, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type page struct {
	status int
	header http.Header
	body   string
}

func (p page) location() string { return p.header.Get("Location") }

func (b *browser) send(t *testing.T, method, path string, form url.Values) page {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, b.app.url+path, strings.NewReader(form.Encode()))
	testhelpers.Ok(t, err, "failed to create request")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		// What browsers without Sec-Fetch-Site send from a page with the policy same-origin.
		req.Header.Set("Origin", b.app.url)
	}
	res, err := b.client.Do(req)
	testhelpers.Ok(t, err, "failed to send %s %s", method, path)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	testhelpers.Ok(t, err, "failed to read response")
	testhelpers.Assert(t, len(res.Header.Values("Set-Cookie")) <= 1, "expected at most one cookie from %s %s", method, path)
	return page{res.StatusCode, res.Header, string(body)}
}

func (b *browser) get(t *testing.T, path string) page {
	t.Helper()
	return b.send(t, http.MethodGet, path, nil)
}

func (b *browser) signUp(t *testing.T, email string) page {
	t.Helper()
	return b.send(t, http.MethodPost, "/signup", url.Values{
		"email": {email}, "password": {testPassword}, "firstName": {"Ingrid"}, "lastName": {"Test"},
	})
}

func (b *browser) logIn(t *testing.T, email, password string) page {
	t.Helper()
	return b.send(t, http.MethodPost, "/login", url.Values{"email": {email}, "password": {password}})
}

// createAccount inserts an account with testPassword and returns its profile ID. Signing up instead would hash the password
// at the real cost, which is slow with the race detector.
func (a *fullApp) createAccount(t *testing.T, email string) int {
	t.Helper()

	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	testhelpers.Ok(t, err, "failed to hash password")
	var id int
	err = a.connPool.QueryRow(t.Context(), `
		with account as (insert into accounts (email, password) values ($1, $2) returning id_account)
		insert into profiles (first_name, last_name, id_account) select 'Ingrid', 'Test', id_account from account
		returning id_profile`, email, hash).Scan(&id)
	testhelpers.Ok(t, err, "failed to insert account")
	return id
}

// newMember returns a browser that is logged in to a new account, and the profile ID of the account.
func (a *fullApp) newMember(t *testing.T, email string) (*browser, int) {
	t.Helper()

	id := a.createAccount(t, email)
	b := a.newBrowser(t)
	testhelpers.Equals(t, "/profile", b.logIn(t, email, testPassword).location())
	return b, id
}

var dataPath = regexp.MustCompile(`data-path="([^"]+)"`)

// inviteLink returns the path in the invite dialog, or an empty string.
func inviteLink(body string) string {
	match := dataPath.FindStringSubmatch(body)
	if match == nil {
		return ""
	}
	return match[1]
}

type linkedParty struct {
	owner       *browser
	idOwner, id int
	link, token string
	path        string
}

func (a *fullApp) newLinkedParty(t *testing.T, name string) linkedParty {
	t.Helper()

	p := linkedParty{}
	p.owner, p.idOwner = a.newMember(t, strings.ToLower(name)+"-owner@example.com")
	created := p.owner.send(t, http.MethodPost, "/parties", url.Values{"partyName": {name + " Club"}})
	p.path = created.location()
	_, err := fmt.Sscanf(p.path, "/parties/%d", &p.id)
	testhelpers.Ok(t, err, "failed to create party")

	p.link = inviteLink(p.owner.send(t, http.MethodPost, p.path+"/invite_link", nil).body)
	p.token = strings.TrimPrefix(p.link, "/join?token=")
	testhelpers.Assert(t, p.link != p.token && p.token != "", "expected an invite link, got %q", p.link)
	return p
}

func TestInviteLink(t *testing.T) {
	t.Parallel()

	app := newFullApp(t, "partymgmt_http_invite_link_schema")
	ctx := context.Background()

	assertPrivate := func(t *testing.T, p page) {
		t.Helper()
		testhelpers.Equals(t, "same-origin", p.header.Get("Referrer-Policy"))
		testhelpers.Equals(t, "no-store", p.header.Get("Cache-Control"))
	}

	tests := map[string]func(t *testing.T){
		"only the owner sees the link, and a reset replaces it": func(t *testing.T) {
			party := app.newLinkedParty(t, "Dialog")
			member, _ := app.newMember(t, "dialog-member@example.com")
			member.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}})

			testhelpers.Equals(t, party.link, inviteLink(party.owner.get(t, party.path).body))
			testhelpers.Equals(t, party.link, inviteLink(party.owner.send(t, http.MethodPost, party.path+"/invite_link", nil).body))
			memberPage := member.get(t, party.path)
			testhelpers.Equals(t, http.StatusOK, memberPage.status)
			testhelpers.Assert(t, !strings.Contains(memberPage.body, party.token), "expected the link to be hidden from members")

			reset := party.owner.send(t, http.MethodPost, party.path+"/invite_link/reset", nil)
			newLink := inviteLink(reset.body)
			testhelpers.Assert(t, newLink != "" && newLink != party.link, "expected a new link, got %q", newLink)
			testhelpers.Assert(t, strings.Contains(reset.body, "The old one no longer works."), "expected a confirmation")

			visitor := app.newBrowser(t)
			testhelpers.Equals(t, http.StatusNotFound, visitor.get(t, party.link).status)
			testhelpers.Equals(t, http.StatusOK, visitor.get(t, newLink).status)
		},
		"links that do not work all get the same page": func(t *testing.T) {
			party := app.newLinkedParty(t, "Broken")
			party.owner.send(t, http.MethodPost, party.path+"/invite_link/reset", nil)
			member, _ := app.newMember(t, "broken-visitor@example.com")

			for _, b := range []*browser{app.newBrowser(t), member} {
				want := b.get(t, "/join?token=unknown")
				testhelpers.Equals(t, http.StatusNotFound, want.status)
				testhelpers.Assert(t, strings.Contains(want.body, "This invite link doesn't work"), "expected the friendly page")
				assertPrivate(t, want)
				for _, link := range []string{party.link, "/join", "/join?token=", "/join?token=%zz", "/join?token=" + strings.Repeat("A", 5000)} {
					got := b.get(t, link)
					testhelpers.Equals(t, want.status, got.status)
					testhelpers.Equals(t, want.body, got.body)
				}
				got := b.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}})
				testhelpers.Equals(t, want.status, got.status)
				testhelpers.Equals(t, want.body, got.body)
			}
			testhelpers.Equals(t, 1, countRows(ctx, t, app.connPool, "party_members", party.id))
		},
		"opening the link changes nothing, and joining twice adds one member": func(t *testing.T) {
			party := app.newLinkedParty(t, "Join")
			visitor, idVisitor := app.newMember(t, "join-visitor@example.com")
			testhelpers.InsertInvitation(ctx, t, app.connPool, party.id, &idVisitor, "join-visitor@example.com")
			accepted := app.telemetry.accepted.Load()

			before := databaseState(ctx, t, app.connPool)
			for _, b := range []*browser{visitor, app.newBrowser(t), party.owner} {
				b.get(t, party.link)
				b.send(t, http.MethodHead, party.link, nil)
			}
			testhelpers.Equals(t, before, databaseState(ctx, t, app.connPool))

			joinPage := visitor.get(t, party.link)
			testhelpers.Equals(t, http.StatusOK, joinPage.status)
			testhelpers.Assert(t, strings.Contains(joinPage.body, "Join Club") && strings.Contains(joinPage.body, "Join Party"), "expected the name and the button")
			assertPrivate(t, joinPage)

			for range 2 {
				joined := visitor.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}})
				testhelpers.Equals(t, http.StatusSeeOther, joined.status)
				testhelpers.Equals(t, party.path, joined.location())
			}
			testhelpers.Equals(t, 2, countRows(ctx, t, app.connPool, "party_members", party.id))
			testhelpers.Equals(t, 0, countRows(ctx, t, app.connPool, "invitations", party.id))
			testhelpers.Equals(t, []string{"Ingrid Test used your invite link to join Join Club"}, ownerNotifications(ctx, t, app.connPool, party.idOwner))
			testhelpers.Equals(t, accepted+1, app.telemetry.accepted.Load())

			for _, member := range []*browser{visitor, party.owner} {
				testhelpers.Equals(t, party.path, member.get(t, party.link).location())
			}
			testhelpers.Assert(t, strings.Contains(visitor.get(t, party.path).body, "You joined Join Club!"), "expected a message")
		},
		"another site cannot make someone join": func(t *testing.T) {
			party := app.newLinkedParty(t, "Foreign")
			visitor, _ := app.newMember(t, "foreign-visitor@example.com")
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, app.url+"/join", strings.NewReader("token="+party.token))
			testhelpers.Ok(t, err, "failed to create request")
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", "https://evil.example")
			res, err := visitor.client.Do(req)
			testhelpers.Ok(t, err, "failed to send request")
			res.Body.Close()
			testhelpers.Equals(t, http.StatusForbidden, res.StatusCode)
			testhelpers.Equals(t, 1, countRows(ctx, t, app.connPool, "party_members", party.id))
		},
		"signing up and logging in leads back to the link once": func(t *testing.T) {
			party := app.newLinkedParty(t, "Signup")
			visitor := app.newBrowser(t)

			landing := visitor.get(t, party.link)
			testhelpers.Assert(t, strings.Contains(landing.body, "Signup Club"), "expected the name of the party")
			testhelpers.Assert(t, !strings.Contains(landing.body, "Join Party"), "expected no button to join")
			testhelpers.Assert(t, !strings.Contains(landing.body, "<title>Signup Club"), "expected no party name in link previews")
			assertPrivate(t, landing)

			signedUp := visitor.signUp(t, "signup-visitor@example.com")
			testhelpers.Assert(t, signedUp.location() == "/login", "expected a redirect to /login, got status %d and log %s", signedUp.status, app.log.String())
			visitor.get(t, "/login")
			testhelpers.Equals(t, "/login", visitor.logIn(t, "signup-visitor@example.com", "1Mistyped").location())
			testhelpers.Equals(t, party.link, visitor.logIn(t, "signup-visitor@example.com", testPassword).location())
			testhelpers.Equals(t, http.StatusOK, visitor.get(t, party.link).status)
			testhelpers.Equals(t, "/profile", visitor.logIn(t, "signup-visitor@example.com", testPassword).location())
		},
		"a login that is refused after too many failures keeps the link": func(t *testing.T) {
			party := app.newLinkedParty(t, "Refused")
			app.createAccount(t, "refused-visitor@example.com")
			app.createAccount(t, "refused-visitor-2@example.com")
			visitor := app.newBrowser(t)
			visitor.get(t, party.link)
			for range identityaccess.MaxFailedLogins {
				testhelpers.Equals(t, "/login", visitor.logIn(t, "refused-visitor@example.com", "1Mistyped").location())
			}

			testhelpers.Equals(t, "/login", visitor.logIn(t, "refused-visitor@example.com", testPassword).location())
			testhelpers.Assert(t, strings.Contains(visitor.get(t, "/login").body, "Too many failed attempts for this email."), "expected the login to be refused")
			testhelpers.Equals(t, party.link, visitor.logIn(t, "refused-visitor-2@example.com", testPassword).location())
		},
		"logging out forgets the link": func(t *testing.T) {
			party := app.newLinkedParty(t, "Logout")
			app.createAccount(t, "logout-visitor@example.com")
			visitor := app.newBrowser(t)
			visitor.get(t, party.link)
			visitor.send(t, http.MethodPost, "/logout", nil)
			testhelpers.Equals(t, "/profile", visitor.logIn(t, "logout-visitor@example.com", testPassword).location())
		},
		"a login that ended while the page was open leads back to the link": func(t *testing.T) {
			party := app.newLinkedParty(t, "Expired")
			app.createAccount(t, "expired-visitor@example.com")
			visitor := app.newBrowser(t)
			testhelpers.Equals(t, party.link, visitor.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}}).location())
			visitor.get(t, party.link)
			testhelpers.Equals(t, party.link, visitor.logIn(t, "expired-visitor@example.com", testPassword).location())
		},
		"the client cannot choose where a login leads": func(t *testing.T) {
			app.createAccount(t, "redirect-visitor@example.com")
			visitor := app.newBrowser(t)
			evil := "https://evil.example/"
			query := "?" + url.Values{"token": {evil}, "returnPath": {evil}, "next": {evil}}.Encode()
			visitor.get(t, "/join"+query)
			visitor.send(t, http.MethodPost, "/join", url.Values{"token": {evil}})
			visitor.get(t, "/login"+query)
			login := visitor.send(t, http.MethodPost, "/login"+query, url.Values{
				"email": {"redirect-visitor@example.com"}, "password": {testPassword}, "returnPath": {evil}, "next": {evil},
			})
			testhelpers.Equals(t, "/profile", login.location())
		},
	}
	// Not parallel, because some of them compare the whole database.
	for name, test := range tests {
		t.Run(name, test)
	}
}

func TestInviteLink_TokenIsNotRecorded(t *testing.T) {
	t.Parallel()

	app := newFullApp(t, "partymgmt_http_invite_link_secret_schema")
	ctx := context.Background()
	party := app.newLinkedParty(t, "Secret")
	tokens := []string{party.token}
	member, _ := app.newMember(t, "secret-member@example.com")

	// Every way to use the link, including those that fail.
	app.newBrowser(t).get(t, party.link)
	app.newBrowser(t).send(t, http.MethodPost, "/join", url.Values{"token": {party.token}})
	member.get(t, party.link)
	member.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}})
	member.get(t, party.link)
	party.owner.get(t, party.path)
	reset := inviteLink(party.owner.send(t, http.MethodPost, party.path+"/invite_link/reset", nil).body)
	tokens = append(tokens, strings.TrimPrefix(reset, "/join?token="))
	member.get(t, party.link)
	member.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}})

	// Cross-origin requests are logged.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, app.url+reset, nil)
	testhelpers.Ok(t, err, "failed to create request")
	req.Header.Set("Origin", "https://evil.example")
	res, err := member.client.Do(req)
	testhelpers.Ok(t, err, "failed to send request")
	res.Body.Close()
	testhelpers.Equals(t, http.StatusForbidden, res.StatusCode)

	// So are errors of the server.
	_, err = app.connPool.Exec(ctx, "alter table parties rename to parties_gone")
	testhelpers.Ok(t, err, "failed to rename table")
	testhelpers.Equals(t, http.StatusInternalServerError, member.get(t, reset).status)
	testhelpers.Equals(t, http.StatusInternalServerError, member.send(t, http.MethodPost, reset, url.Values{"token": tokens[1:]}).status)

	log := app.log.String()
	testhelpers.Assert(t, strings.Contains(log, `"path":"/join"`), "expected the errors to be logged")
	names := map[string]bool{}
	var recorded strings.Builder
	for _, span := range app.spans.GetSpans() {
		names[span.Name] = true
		fmt.Fprintf(&recorded, "%s %v %v %v\n", span.Name, span.Attributes, span.Events, span.Status)
	}
	for _, name := range []string{"GET /join", "POST /join", "PartyRepository.LockPartyByInviteToken"} {
		testhelpers.Assert(t, names[name], "expected a span %q", name)
	}
	testhelpers.Assert(t, strings.Contains(recorded.String(), "invite_token = $1"), "expected the queries to be recorded")
	for _, token := range tokens {
		testhelpers.Assert(t, len(token) >= 26, "expected a token, got %q", token)
		testhelpers.Assert(t, !strings.Contains(log, token), "expected no token in the log")
		testhelpers.Assert(t, !strings.Contains(recorded.String(), token), "expected no token in the spans")
	}
}

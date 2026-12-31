package web

import (
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// maxLoggedValueLength caps, in bytes, the request values that are logged through loggableValue, because clients choose them.
const maxLoggedValueLength = 256

type Route struct {
	Path               string
	Handler            http.HandlerFunc
	AuthenticatedRoute bool
	// SkipAuthentication serves the route without looking up the user, so that it works without the database. It cannot be
	// combined with AuthenticatedRoute.
	SkipAuthentication bool
}

type routeRegisterer interface {
	RegisterRoutes() []Route
}

type AuthMiddlewares interface {
	AuthenticateMiddleware() func(http.HandlerFunc) http.HandlerFunc
	AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc
}

// Routes builds the app handler. It serves assets under /dist/ and the routes of each registerer. The caller has to wrap it
// in one otelhttp handler with route tracking, because a second one would count every request twice.
func Routes(logger *slog.Logger, assets fs.FS, authMiddlewares AuthMiddlewares, registerers ...routeRegisterer) http.Handler {
	router := http.NewServeMux()

	authenticatorMW := authMiddlewares.AuthenticateMiddleware()
	requireAuthMW := authMiddlewares.AuthenticatedMiddleware()

	// Create a file server handler
	fileServer := http.FileServer(http.FS(assets))
	router.Handle("/dist/", http.StripPrefix("/dist", cacheFingerprinted(fileServer)))

	for _, resisterer := range registerers {
		routes := resisterer.RegisterRoutes()
		for _, r := range routes {
			// Runs after authentication, so that logged out users are still sent to the login page.
			handlerFunc := keepPrivatePagesOutOfCaches(rejectInvalidForm(logger, r.Handler))
			if r.AuthenticatedRoute {
				handlerFunc = requireAuthMW(handlerFunc)
			}
			if !r.SkipAuthentication {
				handlerFunc = authenticatorMW(handlerFunc)
			}

			router.Handle(r.Path, handlerFunc)
		}
	}

	// Rejects state-changing requests that browsers report as coming from another origin. The route middleware adds the
	// matched route to the telemetry of the otelhttp handler around the app.
	handler := newCrossOriginProtection(logger).Handler(otelhttp.RouteMiddleware(router))

	return compress(handler)
}

// keepPrivatePagesOutOfCaches stops browsers from storing responses to logged in users, because going back would show them
// after logging out. It has to run after authentication. No-cache is not enough: browsers do not check a stored page again
// when they go back to it. Clear-Site-Data on logout is not either, because Chromium still restores pages it kept in memory.
// Browsers cannot go back to a page that answers a POST without storing it, so forms that only logged in users get need the
// data-page-url attribute.
func keepPrivatePagesOutOfCaches(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if IsAuthenticated(r.Context()) {
			w.Header().Set("Cache-Control", "no-store")
		}
		next(w, r)
	}
}

// WithoutPrivateDataInSpan blanks what otelhttp records on the span of a request that must not leave the app: the query,
// because a hand-built request can put a password in it, and the network address of the visitor. Every otelhttp handler
// needs this option.
func WithoutPrivateDataInSpan() otelhttp.Option {
	// Span options are applied after the attributes of the request, and the last value of an attribute wins.
	return otelhttp.WithSpanOptions(trace.WithAttributes(
		attribute.String("url.query", ""),
		// From X-Forwarded-For, or else from the connection.
		attribute.String("client.address", ""),
		attribute.String("network.peer.address", ""),
		attribute.Int("network.peer.port", 0),
	))
}

// newCrossOriginProtection responds to rejected requests like the default does, but also logs them.
func newCrossOriginProtection(logger *slog.Logger) *http.CrossOriginProtection {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The deny handler is not told the reason, so check again to get it.
		msg := http.StatusText(http.StatusForbidden)
		if err := protection.Check(r); err != nil {
			msg = err.Error()
		}

		logger.WarnContext(r.Context(), "rejected cross-origin request",
			slog.String("reason", msg),
			slog.String("method", loggableValue(r.Method)),
			slog.String("path", loggableValue(r.URL.Path)),
			slog.String("origin", loggableValue(r.Header.Get("Origin"))),
			slog.String("secFetchSite", loggableValue(r.Header.Get("Sec-Fetch-Site"))),
		)
		http.Error(w, msg, http.StatusForbidden)
	}))

	return protection
}

// loggableValue shortens a value that the client chose. It also replaces invalid UTF-8, which log exporters may refuse.
func loggableValue(value string) string {
	return strings.ToValidUTF8(value[:min(len(value), maxLoggedValueLength)], "?")
}

// cacheFingerprinted lets browsers keep assets forever, because a changed asset gets a new name. The manifest is the only
// file with a fixed name. The file server removes the header again when it responds with an error.
func cacheFingerprinted(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/manifest.json" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		next.ServeHTTP(w, r)
	})
}

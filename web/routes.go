package web

import (
	"io/fs"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

type Route struct {
	Path               string
	Handler            http.HandlerFunc
	AuthenticatedRoute bool
}

type routeRegisterer interface {
	RegisterRoutes() []Route
}

type AuthMiddlewares interface {
	AuthenticateMiddleware() func(http.HandlerFunc) http.HandlerFunc
	AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc
}

// Routes builds the app handler. It serves assets under /dist/ and the routes of each registerer.
func Routes(assets fs.FS, authMiddlewares AuthMiddlewares, registerers ...routeRegisterer) http.Handler {
	router := http.NewServeMux()

	authenticatorMW := authMiddlewares.AuthenticateMiddleware()
	requireAuthMW := authMiddlewares.AuthenticatedMiddleware()

	// Create a file server handler
	fileServer := http.FileServer(http.FS(assets))
	router.Handle("/dist/", http.StripPrefix("/dist", cacheFingerprinted(fileServer)))

	for _, resisterer := range registerers {
		routes := resisterer.RegisterRoutes()
		for _, r := range routes {
			handlerFunc := r.Handler
			if r.AuthenticatedRoute {
				handlerFunc = requireAuthMW(handlerFunc)
			}
			handlerFunc = otelhttp.NewHandler(authenticatorMW(handlerFunc), r.Path).(http.HandlerFunc)

			router.Handle(r.Path, handlerFunc)
		}
	}

	// Rejects state-changing requests that browsers report as coming from another origin.
	return http.NewCrossOriginProtection().Handler(router)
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

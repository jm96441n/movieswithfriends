package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/jm96441n/movieswithfriends/web"
)

type passthroughMiddlewares struct{}

func (passthroughMiddlewares) AuthenticateMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

func (passthroughMiddlewares) AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

type profileRoutes struct{}

func (profileRoutes) RegisterRoutes() []web.Route {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

	return []web.Route{
		{Path: "GET /profile", Handler: ok},
		{Path: "POST /profile", Handler: ok},
	}
}

func TestRoutes_CrossOriginProtection(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		method  string
		headers map[string]string
		want    int
	}{
		"cross-site post is rejected":             {http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		"mismatched origin post is rejected":      {http.MethodPost, map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
		"same-origin post is allowed":             {http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusOK},
		"matching origin post is allowed":         {http.MethodPost, map[string]string{"Origin": "http://example.com"}, http.StatusOK},
		"cross-site navigation to get is allowed": {http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusOK},
	}

	handler := web.Routes(fstest.MapFS{}, passthroughMiddlewares{}, profileRoutes{})

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(tc.method, "http://example.com/profile", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Errorf("expected status %d, got %d", tc.want, rec.Code)
			}
		})
	}
}

func TestRoutes_ServesAssets(t *testing.T) {
	t.Parallel()

	assets := fstest.MapFS{"app.js": {Data: []byte("console.log('hi')")}}
	handler := web.Routes(assets, passthroughMiddlewares{})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dist/app.js", nil))

	if rec.Code != http.StatusOK || rec.Body.String() != "console.log('hi')" {
		t.Errorf("expected the asset, got status %d and body %q", rec.Code, rec.Body.String())
	}
}

func TestNewCookieStore_CookieAttributes(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	session, err := web.NewCookieStore([]byte("test-key")).Get(req, "session")
	if err != nil {
		t.Fatalf("failed to get session: %v", err)
	}
	if err := session.Save(req, rec); err != nil {
		t.Fatalf("failed to save session: %v", err)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	if c := cookies[0]; c.SameSite != http.SameSiteLaxMode || !c.HttpOnly || !c.Secure {
		t.Errorf("expected SameSite=Lax, HttpOnly and Secure, got %q", c.Raw)
	}
}

func TestRoutes_AssetCaching(t *testing.T) {
	t.Parallel()

	assets := fstest.MapFS{
		"js/main-7b066d7c.js": {Data: []byte("app()")},
		"manifest.json":       {Data: []byte("{}")},
	}
	handler := web.Routes(assets, passthroughMiddlewares{})

	tests := map[string]struct {
		path       string
		wantStatus int
		wantCache  string
	}{
		"fingerprinted asset": {"/dist/js/main-7b066d7c.js", http.StatusOK, "public, max-age=31536000, immutable"},
		"manifest":            {"/dist/manifest.json", http.StatusOK, ""},
		"missing asset":       {"/dist/js/main-00000000.js", http.StatusNotFound, ""},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))

			if rec.Code != tc.wantStatus {
				t.Errorf("expected status %d, got %d", tc.wantStatus, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.wantCache {
				t.Errorf("expected Cache-Control %q, got %q", tc.wantCache, got)
			}
		})
	}
}

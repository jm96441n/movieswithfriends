package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestRedirect(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		headers      []string
		wantStatus   int
		wantLocation string
		wantHXHeader string
	}{
		"browser request": {
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/login",
		},
		"htmx request": {
			headers:      []string{"HX-Request"},
			wantStatus:   http.StatusOK,
			wantHXHeader: "/login",
		},
		"boosted htmx request": {
			headers:      []string{"HX-Request", "HX-Boosted"},
			wantStatus:   http.StatusOK,
			wantHXHeader: "/login",
		},
		"htmx history request": {
			headers:      []string{"HX-Request", "HX-History-Restore-Request"},
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/login",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/parties/", nil)
			for _, header := range tc.headers {
				req.Header.Set(header, "true")
			}
			rec := httptest.NewRecorder()
			web.Redirect(rec, req, "/login")

			testhelpers.Equals(t, tc.wantStatus, rec.Code)
			testhelpers.Equals(t, tc.wantLocation, rec.Header().Get("Location"))
			testhelpers.Equals(t, tc.wantHXHeader, rec.Header().Get("HX-Redirect"))
			testhelpers.Equals(t, []string{"HX-Request, HX-History-Restore-Request"}, rec.Header().Values("Vary"))
		})
	}
}

package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestWantsFragment(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		headers []string
		want    bool
	}{
		"browser request":                      {want: false},
		"htmx request":                         {headers: []string{"HX-Request"}, want: true},
		"history request":                      {headers: []string{"HX-History-Restore-Request"}, want: false},
		"history request marked as htmx's too": {headers: []string{"HX-Request", "HX-History-Restore-Request"}, want: false},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/movies?search=heat", nil)
			for _, header := range tc.headers {
				req.Header.Set(header, "true")
			}
			rec := httptest.NewRecorder()

			testhelpers.Equals(t, tc.want, web.WantsFragment(rec, req))
			testhelpers.Equals(t, []string{"HX-Request, HX-History-Restore-Request"}, rec.Header().Values("Vary"))
		})
	}
}

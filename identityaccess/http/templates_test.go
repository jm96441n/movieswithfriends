package http_test

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/identityaccess/services"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestPageData_LogValueOmitsPersonalData(t *testing.T) {
	t.Parallel()

	const (
		hash      = "$2a$10$stored-hash"
		partyName = "Secret Surprise Party"
	)
	profile := &identityaccess.Profile{
		ID: 5, FirstName: "Jane", LastName: "Doe",
		Account: identityaccess.Account{ID: 7, Email: "jane@example.com", Password: []byte(hash)},
	}
	base := web.BaseTemplateData{CurrentPagePath: "/page", FullName: "Jane Doe", UserEmail: "jane@example.com"}

	pageData := services.ProfilePageData{Profile: profile}
	movieData := services.MovieData{NumPages: 2, CurPage: 1, WatchedMovies: []partymgmt.PartyMovie{{ID: 3, PartyName: partyName}}}
	profiles := identityaccesshttp.ProfilesTemplateData{Profile: profile, BaseTemplateData: base}
	signup := identityaccesshttp.SignupTemplateData{FirstName: "Jane", LastName: "Doe", Email: "jane@example.com", BaseTemplateData: base}

	tests := map[string]struct {
		byValue, byPointer any
		want               string
	}{
		"profile page data":      {pageData, &pageData, "profileID"},
		"movie data":             {movieData, &movieData, "numPages"},
		"base template data":     {base, &base, "/page"},
		"profiles template data": {profiles, &profiles, "/page"},
		"signup template data":   {signup, &signup, "/page"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			for _, handler := range []slog.Handler{slog.NewJSONHandler(&buf, nil), slog.NewTextHandler(&buf, nil)} {
				logger := slog.New(handler)
				logger.Info("by value", "logged", tc.byValue)
				logger.Info("by pointer", "logged", tc.byPointer)
			}

			out := buf.String()
			for _, secret := range []string{"Jane", "Doe", "jane@example.com", partyName, hash, base64.StdEncoding.EncodeToString([]byte(hash))} {
				if strings.Contains(out, secret) {
					t.Errorf("log output contains %q: %s", secret, out)
				}
			}
			if got := strings.Count(out, tc.want); got != 4 {
				t.Errorf("expected %s in all four log lines, found %d: %s", tc.want, got, out)
			}
		})
	}
}

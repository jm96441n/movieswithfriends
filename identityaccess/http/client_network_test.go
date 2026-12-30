package http_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

const clientIPHeader = "CF-Connecting-IP"

func TestClientNetwork(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		values []string
		// want is empty if the client is unknown.
		want string
	}{
		"IPv4":                 {[]string{"203.0.113.7"}, "203.0.113.7/32"},
		"IPv4 in IPv6":         {[]string{"::ffff:203.0.113.7"}, "203.0.113.7/32"},
		"IPv6":                 {[]string{"2001:db8:1:2:3:4:5:6"}, "2001:db8:1:2::/64"},
		"other form of IPv6":   {[]string{"2001:0DB8:0001:0002::9"}, "2001:db8:1:2::/64"},
		"IPv6 with a zone":     {[]string{"fe80::1%eth0"}, "fe80::/64"},
		"missing":              {nil, ""},
		"empty":                {[]string{""}, ""},
		"repeated":             {[]string{"203.0.113.7", "203.0.113.8"}, ""},
		"repeated, same value": {[]string{"203.0.113.7", "203.0.113.7"}, ""},
		"list":                 {[]string{"203.0.113.7, 203.0.113.8"}, ""},
		"with a port":          {[]string{"203.0.113.7:1234"}, ""},
		"network":              {[]string{"203.0.113.0/24"}, ""},
		"not an address":       {[]string{"secret-value"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			header := http.Header{}
			for _, value := range tc.values {
				header.Add(clientIPHeader, value)
			}
			// The case of the configured name does not matter.
			got, err := identityaccesshttp.ClientNetwork(header, strings.ToLower(clientIPHeader))

			if tc.want != "" {
				testhelpers.Ok(t, err, "expected the address to be accepted")
				testhelpers.Equals(t, netip.MustParsePrefix(tc.want), got)
				return
			}
			testhelpers.Assert(t, err != nil && !got.IsValid(), "expected an error and no network, got %v and %s", err, got)
			for _, value := range tc.values {
				testhelpers.Assert(t, value == "" || !strings.Contains(err.Error(), value), "expected the error not to contain the value, got %v", err)
			}
		})
	}
}

func TestLoginHandler_LimitsFailuresPerClient(t *testing.T) {
	t.Parallel()

	const (
		incorrect = "Email/Password combination is incorrect"
		client    = "203.0.113.7"
	)

	env := newProfileEditEnv(t, "identityaccess_http_login_client_limit_schema")
	known := env.createProfile(t, "client-limit@example.com").Account.Email

	// Hashes with the lowest cost, because the real ones would make this many failed logins take minutes under -race.
	hash, err := bcrypt.GenerateFromPassword([]byte(profileEditPassword), bcrypt.MinCost)
	testhelpers.Ok(t, err, "failed to hash the password")
	failing := make([]string, identityaccess.MaxFailedLoginsPerClient/identityaccess.MaxFailedLogins)
	for i := range failing {
		profile := env.createProfile(t, fmt.Sprintf("failing%d@example.com", i))
		failing[i] = profile.Account.Email
		_, err := env.connPool.Exec(context.Background(), "UPDATE accounts SET password = $1 WHERE id_account = $2", hash, profile.Account.ID)
		testhelpers.Ok(t, err, "failed to replace the password")
	}

	logIn := func(handlers *identityaccesshttp.Handlers, email, password string, clientIPs ...string) *httptest.ResponseRecorder {
		form := url.Values{"email": {email}, "password": {password}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, ip := range clientIPs {
			req.Header.Add(clientIPHeader, ip)
		}
		rec := httptest.NewRecorder()
		handlers.LoginHandler(rec, req)
		return rec
	}
	// failUpToLimit reaches the limit per client without exceeding that of any email.
	failUpToLimit := func(t *testing.T, handlers *identityaccesshttp.Handlers, clientIPs ...string) {
		t.Helper()
		for _, email := range failing {
			for range identityaccess.MaxFailedLogins {
				assertLoginRedirect(t, logIn(handlers, email, "1WrongPassword", clientIPs...), web.FlashFocusedErrorKey, incorrect)
			}
		}
	}

	t.Run("header configured", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		handlers := env.newHandlers(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
		handlers.ClientIPHeader = clientIPHeader
		failUpToLimit(t, handlers, client)

		for _, email := range []string{known, "new-unknown@example.com"} {
			buf.Reset()
			assertLoginRedirect(t, logIn(handlers, email, profileEditPassword, client), web.FlashFocusedErrorKey, "Too many failed logins from your network. Try again in 15 minutes.")
			records := recordsAboveDebug(buf.String())
			testhelpers.Assert(t, len(records) == 1, "expected one record above debug level, got %s", buf.String())
			testhelpers.Assert(t, strings.Contains(records[0], `"level":"WARN","msg":"login refused: too many failed logins from the client network"`), "expected a warning, got %s", records[0])
			testhelpers.Assert(t, !strings.Contains(buf.String(), client), "expected the address not to be logged, got %s", buf.String())
		}

		testhelpers.Equals(t, "/profile", logIn(handlers, known, profileEditPassword, "203.0.113.8").Header().Get("Location"))
	})

	t.Run("client unknown", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		handlers := env.newHandlers(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
		handlers.ClientIPHeader = clientIPHeader
		failUpToLimit(t, handlers)

		for reason, clientIPs := range map[string][]string{
			"the header is missing":           nil,
			"the header is repeated":          {client, client},
			"the header is not an IP address": {"secret-value"},
		} {
			buf.Reset()
			testhelpers.Equals(t, "/profile", logIn(handlers, known, profileEditPassword, clientIPs...).Header().Get("Location"))
			records := recordsAboveDebug(buf.String())
			testhelpers.Assert(t, len(records) == 1, "expected one record above debug level, got %s", buf.String())
			testhelpers.Assert(t, strings.Contains(records[0], `"level":"WARN"`) && strings.Contains(records[0], reason), "expected a warning that %s, got %s", reason, records[0])
			for _, ip := range clientIPs {
				testhelpers.Assert(t, !strings.Contains(buf.String(), ip), "expected the value not to be logged, got %s", buf.String())
			}
		}
	})

	t.Run("header not configured", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		handlers := env.newHandlers(t, slog.New(slog.NewJSONHandler(&buf, nil)))
		failUpToLimit(t, handlers, client)
		testhelpers.Equals(t, "/profile", logIn(handlers, known, profileEditPassword, client).Header().Get("Location"))
		testhelpers.Assert(t, !strings.Contains(buf.String(), `"level":"WARN"`), "expected no warnings, got %s", buf.String())
	})
}

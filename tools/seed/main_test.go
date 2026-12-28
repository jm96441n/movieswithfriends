package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testPassword = "s3cret/pw"

var testCreds = DBCreds{Username: "user", Password: testPassword}

// The PG* variables of the shell would change the config that pgx builds.
func TestMain(m *testing.M) {
	for _, env := range os.Environ() {
		name, _, _ := strings.Cut(env, "=")
		if strings.HasPrefix(name, "PG") {
			os.Unsetenv(name)
		}
	}
	os.Exit(m.Run())
}

func TestCheckHostsAreLocal(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		dbHost string
		// remoteHost is the host that the error must name; empty means that all hosts are local
		remoteHost string
	}{
		"localhost":                       {dbHost: "localhost"},
		"localhost in capitals":           {dbHost: "LOCALHOST"},
		"localhost with port":             {dbHost: "localhost:5433"},
		"loopback":                        {dbHost: "127.0.0.1"},
		"other loopback address":          {dbHost: "127.0.0.2:5433"},
		"IPv6 loopback":                   {dbHost: "[::1]"},
		"IPv6 loopback with port":         {dbHost: "[::1]:5433"},
		"unspecified address":             {dbHost: "0.0.0.0"},
		"IPv6 unspecified address":        {dbHost: "[::]:5433"},
		"socket path":                     {dbHost: "/?host=/var/run/postgresql"},
		"several local hosts":             {dbHost: "localhost:5432,127.0.0.1:5433"},
		"remote name":                     {dbHost: "db.example.invalid", remoteHost: "db.example.invalid"},
		"remote name with port":           {dbHost: "db.example.invalid:5432", remoteHost: "db.example.invalid"},
		"compose service name":            {dbHost: "db", remoteHost: "db"},
		"remote name like localhost":      {dbHost: "localhost.example.invalid", remoteHost: "localhost.example.invalid"},
		"remote name like loopback":       {dbHost: "127.0.0.1.example.invalid", remoteHost: "127.0.0.1.example.invalid"},
		"private address":                 {dbHost: "192.168.1.10", remoteHost: "192.168.1.10"},
		"remote IPv6 address":             {dbHost: "[2001:db8::1]:5432", remoteHost: "2001:db8::1"},
		"short form of loopback":          {dbHost: "127.1", remoteHost: "127.1"},
		"remote host after a local one":   {dbHost: "localhost:5432,db.example.invalid:5432", remoteHost: "db.example.invalid"},
		"remote host before a local one":  {dbHost: "db.example.invalid:5432,localhost:5432", remoteHost: "db.example.invalid"},
		"newline after localhost":         {dbHost: "localhost\n", remoteHost: `localhost\n`},
		"query replaces the host":         {dbHost: "localhost/x?host=db.example.invalid&x=", remoteHost: "db.example.invalid"},
		"query adds a host":               {dbHost: "localhost/x?host=localhost,db.example.invalid&x=", remoteHost: "db.example.invalid"},
		"remote host replaced by a local": {dbHost: "db.example.invalid/x?host=localhost&x="},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkHosts(t, tc.dbHost, tc.remoteHost)
		})
	}
}

// An empty host in DB_HOST makes pgx use the PG* variables.
func TestCheckHostsAreLocalWithHostFromPGVariables(t *testing.T) {
	tests := map[string]struct {
		pgHost      string
		serviceHost string
		dbHost      string
		remoteHost  string
	}{
		"local PGHOST":                       {pgHost: "localhost", dbHost: ":5433"},
		"socket path in PGHOST":              {pgHost: "/var/run/postgresql", dbHost: ":5433"},
		"remote PGHOST":                      {pgHost: "db.example.invalid", dbHost: ":5433", remoteHost: "db.example.invalid"},
		"DB_HOST wins over remote PGHOST":    {pgHost: "db.example.invalid", dbHost: "localhost"},
		"local PGSERVICE":                    {serviceHost: "localhost", dbHost: ":5433"},
		"remote PGSERVICE":                   {serviceHost: "db.example.invalid", dbHost: ":5433", remoteHost: "db.example.invalid"},
		"DB_HOST wins over remote PGSERVICE": {serviceHost: "db.example.invalid", dbHost: "localhost"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PGHOST", tc.pgHost)
			t.Setenv("PGSERVICE", "")
			if tc.serviceHost != "" {
				serviceFile := filepath.Join(t.TempDir(), "pg_service.conf")
				err := os.WriteFile(serviceFile, []byte("[seed]\nhost="+tc.serviceHost+"\n"), 0o600)
				if err != nil {
					t.Fatalf("write service file: %v", err)
				}
				t.Setenv("PGSERVICEFILE", serviceFile)
				t.Setenv("PGSERVICE", "seed")
			}
			checkHosts(t, tc.dbHost, tc.remoteHost)
		})
	}
}

func checkHosts(t *testing.T, dbHost, remoteHost string) {
	t.Helper()

	cfg, err := newDBConfig(dbHost, "movies", testCreds)
	if err != nil {
		t.Fatalf("newDBConfig: %v", err)
	}

	err = checkHostsAreLocal(cfg)
	if remoteHost == "" {
		if err != nil {
			t.Fatalf("got error %v, want none", err)
		}
		return
	}
	if !errors.Is(err, ErrRemoteHost) {
		t.Fatalf("got error %v, want %v", err, ErrRemoteHost)
	}
	if !strings.Contains(err.Error(), `"`+remoteHost+`"`) {
		t.Errorf("error %q does not name the host %q", err, remoteHost)
	}
}

func TestNewDBConfigErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		dbHost  string
		wantErr error
	}{
		"empty host":           {dbHost: "", wantErr: ErrMissingDBHost},
		"port not a number":    {dbHost: "localhost:abc"},
		"port out of range":    {dbHost: "localhost:99999"},
		"space in host":        {dbHost: "local host"},
		"unclosed bracket":     {dbHost: "[::1"},
		"bad escape":           {dbHost: "localhost%zz"},
		"unknown ssl mode":     {dbHost: "localhost/x?sslmode=bad&x="},
		"URL":                  {dbHost: "postgres://u:h0stpw@db.example.invalid:5432/prod", wantErr: ErrDBHostIsURL},
		"URL of a local host":  {dbHost: "postgresql://u:h0stpw@localhost/prod", wantErr: ErrDBHostIsURL},
		"URL without username": {dbHost: "postgres://localhost?password=h0stpw", wantErr: ErrDBHostIsURL},
		"username and host":    {dbHost: "u:h0stpw@localhost", wantErr: ErrDBHostIsURL},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := newDBConfig(tc.dbHost, "movies", testCreds)
			if err == nil {
				t.Fatal("got no error")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("got error %v, want %v", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "h0stpw") {
				t.Errorf("error contains the password: %v", err)
			}
		})
	}
}

func TestHostAddrs(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		dbHost string
		want   []string
	}{
		"one host":      {dbHost: "localhost:5433", want: []string{"localhost:5433"}},
		"IPv6":          {dbHost: "[::1]:5433", want: []string{"[::1]:5433"}},
		"several hosts": {dbHost: "localhost:5433,db.example.invalid:5432", want: []string{"localhost:5433", "db.example.invalid:5432"}},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg, err := newDBConfig(tc.dbHost, "movies", testCreds)
			if err != nil {
				t.Fatalf("newDBConfig: %v", err)
			}
			got := hostAddrs(cfg)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

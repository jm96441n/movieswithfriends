package web

import (
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jm96441n/movieswithfriends/ui"
)

func TestInitTemplateCacheParsesAllTemplates(t *testing.T) {
	t.Parallel()

	rr := &Renderer{}
	if err := rr.initTemplateCache(ui.TemplateFS); err != nil {
		t.Fatalf("failed to build template cache: %v", err)
	}
	if len(rr.templateCache) == 0 {
		t.Fatal("expected template cache to be populated")
	}
}

func TestInitTemplateCacheReturnsErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]func(t *testing.T){
		"broken template": func(t *testing.T) {
			t.Parallel()

			filesystem := fstest.MapFS{
				"html/base.gohtml":         {Data: []byte(`{{ define "base" }}{{ end }}`)},
				"html/partials/nav.gohtml": {Data: []byte(`{{ define "nav" }}{{ end }}`)},
				"html/pages/broken.gohtml": {Data: []byte(`{{ if }}`)},
			}

			rr := &Renderer{}
			err := rr.initTemplateCache(filesystem)
			if err == nil {
				t.Fatal("expected an error for a template that does not parse")
			}
			if !strings.Contains(err.Error(), "html/pages/broken.gohtml") {
				t.Errorf("expected error to name the broken template, got: %v", err)
			}
			if rr.templateCache != nil {
				t.Error("expected no partial template cache to be kept")
			}
		},
		"missing template directory": func(t *testing.T) {
			t.Parallel()

			rr := &Renderer{}
			err := rr.initTemplateCache(fstest.MapFS{})
			if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("expected fs.ErrNotExist, got: %v", err)
			}
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

func TestNewRendererReturnsTemplateErrors(t *testing.T) {
	t.Parallel()

	filesystem := fstest.MapFS{
		"html/base.gohtml":         {Data: []byte(`{{ define "base" }}{{ end }}`)},
		"html/partials/nav.gohtml": {Data: []byte(`{{ define "nav" }}{{ end }}`)},
		"html/pages/broken.gohtml": {Data: []byte(`{{ if }}`)},
	}

	renderer, err := newRenderer(filesystem, nil, nil, nil)
	if err == nil {
		t.Fatal("expected an error for a template that does not parse")
	}
	if !strings.Contains(err.Error(), "html/pages/broken.gohtml") {
		t.Errorf("expected error to name the broken template, got: %v", err)
	}
	if renderer != nil {
		t.Error("expected no renderer to be returned with the error")
	}
}

func TestCountNoun(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		count int
		noun  string
		want  string
	}{
		"none":        {0, "movie", "0 movies"},
		"one":         {1, "movie", "1 movie"},
		"two":         {2, "movie", "2 movies"},
		"one member":  {1, "member", "1 member"},
		"ends in one": {21, "member", "21 members"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := countNoun(tc.count, tc.noun); got != tc.want {
				t.Errorf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

func TestHasLongWord(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		text string
		want bool
	}{
		"empty":                       {"", false},
		"long text of short words":    {"The Lord of the Rings: The Fellowship of the Ring", false},
		"16 characters":               {"Extraterrestrial", false},
		"16 characters, 32 bytes":     {strings.Repeat("é", 16), false},
		"17 characters":               {strings.Repeat("a", 17), true},
		"long word after a short one": {"The " + strings.Repeat("a", 17), true},
		"hyphenated words":            {"E.T. the Extra-Terrestrial", false},
		"long word after a hyphen":    {"The-" + strings.Repeat("a", 17), true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := hasLongWord(tc.text); got != tc.want {
				t.Errorf("expected %v, got %v", tc.want, got)
			}
		})
	}
}

func TestFormatStringDate(t *testing.T) {
	t.Parallel()

	formatStringDate, ok := (&Renderer{logger: slog.New(slog.DiscardHandler)}).templFunctions()["formatStringDate"].(func(string) string)
	if !ok {
		t.Fatal("expected formatStringDate to take and return a string")
	}

	tests := map[string]struct {
		in   string
		want string
	}{
		"last day of a month": {"1999-03-31", "Mar 31, 1999"},
		"first day of a year": {"2000-01-01", "Jan 01, 2000"},
		"missing":             {"", ""},
		"invalid":             {"soon", ""},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := formatStringDate(tc.in); got != tc.want {
				t.Errorf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

func TestFormatTimesInDisplayZone(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		function string
		in       time.Time
		want     string
	}{
		"month, last evening of the month":    {"formatDate", time.Date(2026, time.July, 1, 3, 30, 0, 0, time.UTC), "June 2026"},
		"month, first moment of the month":    {"formatDate", time.Date(2026, time.July, 1, 4, 0, 0, 0, time.UTC), "July 2026"},
		"date, evening":                       {"formatFullDate", time.Date(2026, time.January, 1, 4, 30, 0, 0, time.UTC), "Dec 31, 2025"},
		"time, winter":                        {"formatDateTime", time.Date(2026, time.January, 1, 4, 30, 0, 0, time.UTC), "Dec 31, 2025 11:30 PM EST"},
		"time, summer":                        {"formatDateTime", time.Date(2026, time.July, 4, 16, 5, 0, 0, time.UTC), "Jul 4, 2026 12:05 PM EDT"},
		"time, server zone ahead of New York": {"formatDateTime", time.Date(2026, time.July, 5, 1, 5, 0, 0, time.FixedZone("JST", 9*60*60)), "Jul 4, 2026 12:05 PM EDT"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			format, ok := (&Renderer{}).templFunctions()[tc.function].(func(time.Time) string)
			if !ok {
				t.Fatalf("expected %s to take a time and return a string", tc.function)
			}
			if got := format(tc.in); got != tc.want {
				t.Errorf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

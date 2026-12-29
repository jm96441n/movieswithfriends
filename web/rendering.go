package web

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // for displayZone on machines without zone data
	"unicode"
	"unicode/utf8"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/ui"
)

// Renderer writes pages, fragments and error responses for the HTTP handlers. See RENDERING.md.
type Renderer struct {
	templateCache map[string]*template.Template
	sessionStore  *SessionAccessor
	assetLoader   *Loader
	logger        *slog.Logger
}

// NewRenderer builds a Renderer, returning an error if any template fails to parse.
func NewRenderer(logger *slog.Logger, sessionStore *SessionAccessor, loader *Loader) (*Renderer, error) {
	return newRenderer(ui.TemplateFS, logger, sessionStore, loader)
}

// newRenderer is NewRenderer with the templates read from filesystem, so that tests can supply broken ones.
func newRenderer(filesystem fs.FS, logger *slog.Logger, sessionStore *SessionAccessor, loader *Loader) (*Renderer, error) {
	r := Renderer{
		sessionStore: sessionStore,
		assetLoader:  loader,
		logger:       logger,
	}

	if err := r.initTemplateCache(filesystem); err != nil {
		return nil, fmt.Errorf("failed to initialize template cache: %w", err)
	}

	return &r, nil
}

// Render renders a full page template with the base layout.
func (rr *Renderer) Render(w http.ResponseWriter, r *http.Request, status int, page string, data interface{}) {
	ts, ok := rr.templateCache[page]

	if !ok {
		rr.ServerError(w, r, fmt.Errorf("template does not exist for page %q", page))
		return
	}

	buf := bytes.NewBuffer([]byte{})

	// write to the buffer to check if we have any template errors before rendering the response
	err := ts.ExecuteTemplate(buf, "base", data)
	if err != nil {
		rr.ServerError(w, r, err)
		return
	}

	w.WriteHeader(status)

	buf.WriteTo(w)
}

// RenderPartial renders a partial template without the base layout.
// This is typically used for HTMX responses.
func (rr *Renderer) RenderPartial(w http.ResponseWriter, r *http.Request, status int, page string, data interface{}) {
	ts, ok := rr.templateCache[page]

	ctx, span, _ := metrics.SpanFromContext(r.Context(), "Renderer.RenderPartial")
	defer span.End()

	if !ok {
		rr.ServerError(w, r, fmt.Errorf("template does not exist for page %q", page))
		return
	}

	tmplName := filepath.Base(page)

	buf := bytes.NewBuffer([]byte{})
	// write to the buffer to check if we have any template errors before rendering the response
	err := ts.ExecuteTemplate(buf, tmplName, data)
	if err != nil {
		rr.ServerError(w, r, err)
		return
	}

	rr.logger.InfoContext(ctx, "rendering template", slog.Any("template", page))

	w.WriteHeader(status)

	buf.WriteTo(w)
}

// ServerError logs the error and returns a 500 Internal Server Error response. The query is not logged, because a
// hand-built request can put a password in it.
func (rr *Renderer) ServerError(w http.ResponseWriter, r *http.Request, err error) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "serverError")
	defer span.End()

	rr.logger.ErrorContext(ctx, err.Error(), slog.String("method", loggableValue(r.Method)), slog.String("path", loggableValue(r.URL.Path)))
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}

// ClientError responds with the status and its standard text. The message is not used yet.
// TODO: show the message to the user, on the page that they are on
func (rr *Renderer) ClientError(w http.ResponseWriter, r *http.Request, status int, message string) {
	http.Error(w, http.StatusText(status), status)
}

func (rr *Renderer) initTemplateCache(filesystem fs.FS) error {
	cache := make(map[string]*template.Template)

	err := fs.WalkDir(filesystem, "html", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("failed to walk %q: %w", path, err)
		}

		if d.IsDir() {
			return nil
		}

		name, _ := strings.CutPrefix(path, "html/pages/")
		base := "html/pages"
		if strings.Contains(path, "html/partials/") {
			name, _ = strings.CutPrefix(path, "html/")
			base = "html"
		}

		var patterns []string
		isPartial := strings.Contains(name, "partials")

		if isPartial {
			patterns = []string{path}
			paths := strings.Split(name, "/")

			if len(paths) > 1 && paths[0] != "partials" {
				pageGroup := paths[0]
				patterns = append(patterns, fmt.Sprintf("%s/%s/partials/*.gohtml", base, pageGroup))
			}
		} else {
			patterns = []string{
				"html/base.gohtml",
				"html/partials/*.gohtml",
			}

			paths := strings.Split(name, "/")
			if len(paths) > 1 && partialDirExist(filesystem, paths[0]) {
				pageGroup := paths[0]
				patterns = append(patterns, fmt.Sprintf("%s/%s/partials/*.gohtml", base, pageGroup))
			}
			patterns = append(patterns, path)
		}

		// parse the base template file into a template set
		ts, err := template.New(name).Funcs(rr.templFunctions()).ParseFS(filesystem, patterns...)
		if err != nil {
			return fmt.Errorf("failed to parse template %q: %w", path, err)
		}

		cache[name] = ts
		return nil
	})
	if err != nil {
		return err
	}

	rr.templateCache = cache
	return nil
}

func partialDirExist(filesystem fs.FS, dir string) bool {
	_, err := fs.Stat(filesystem, fmt.Sprintf("html/pages/%s/partials", dir))
	return err == nil
}

// countNoun returns the count with its noun, such as "1 movie" or "2 movies". The noun is the
// singular of one that takes an s in the plural.
func countNoun(count int, noun string) string {
	if count != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", count, noun)
}

// hasLongWord reports whether the text has a word of more than 16 characters. Table cells with one need text-break, or the
// word can make the table wider than a phone. Other cells must not have it, because it lets the column get narrower than
// their words. A hyphen separates words, because browsers can break the line after it.
func hasLongWord(text string) bool {
	words := strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == '-' })
	return slices.ContainsFunc(words, func(word string) bool {
		return utf8.RuneCountInString(word) > 16
	})
}

// displayZone is the time zone in which the site shows times to everybody, whatever the zone of the server is.
var displayZone = mustLoadLocation("America/New_York")

// mustLoadLocation panics if the zone cannot be loaded, which only a wrong name can cause because the binary embeds
// time/tzdata.
func mustLoadLocation(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		panic(fmt.Sprintf("failed to load time zone %q: %v", name, err))
	}
	return zone
}

func (rr *Renderer) templFunctions() template.FuncMap {
	return template.FuncMap{
		"navClasses": func(currentPath, targetPath string) string {
			if currentPath == targetPath {
				return "active"
			}
			return ""
		},
		"countNoun":   countNoun,
		"hasLongWord": hasLongWord,
		"join":        strings.Join,
		"joinGenres": func(genres []partymgmt.Genre) string {
			res := ""
			for i, g := range genres {
				if i == 0 {
					res = g.Name
				} else {
					res = fmt.Sprintf("%s, %s", res, g.Name)
				}
			}
			return res
		},
		"timeToDuration": func(minutes int) string {
			hours := minutes / 60
			mins := minutes % 60
			return fmt.Sprintf("%dh %dm", hours, mins)
		},
		"formatDate": func(date time.Time) string {
			return date.In(displayZone).Format("January 2006")
		},
		"isInvalidClass": func(invalid *bool) string {
			if invalid == nil {
				return ""
			}
			val := *invalid
			if val {
				return "is-invalid"
			}

			return "is-valid"
		},
		"fieldAria": fieldAria,
		"activeIfCurrentPageForPagination": func(currentPage, targetPage int) string {
			if currentPage == targetPage {
				return "active"
			}
			return ""
		},
		"pageNums": func(curPage, numPages int) []int {
			pages := make([]int, 0, 3)
			// when on the first page show the following 2 pages
			// when on the last page show the previous 2 pages
			// when on a page in the middle show the previous page, current page, and next page
			switch curPage {
			case 1:
				for i := curPage; i <= numPages && i < curPage+3; i++ {
					pages = append(pages, i)
				}
			case numPages:
				for i := max(1, curPage-2); i <= numPages; i++ {
					pages = append(pages, i)
				}
			default:
				for i := curPage - 1; i <= curPage+1; i++ {
					pages = append(pages, i)
				}
			}

			return pages
		},
		"assetPath": rr.assetPath,
		"sanitizeToID": func(input string) string {
			// If empty string, return a default
			if len(strings.TrimSpace(input)) == 0 {
				return "id"
			}

			// Convert to lowercase and trim spaces
			s := strings.ToLower(strings.TrimSpace(input))

			// Replace any whitespace with hyphens
			s = strings.Join(strings.Fields(s), "-")

			// Remove all characters except letters, numbers, hyphens, underscores, periods
			reg := regexp.MustCompile(`[^a-z0-9\-_.]+`)
			s = reg.ReplaceAllString(s, "")

			// Ensure it starts with a letter
			if len(s) > 0 && !unicode.IsLetter(rune(s[0])) {
				s = "id-" + s
			}

			// Handle empty string after sanitization
			if s == "" {
				return "id"
			}

			return s
		},
		"formatBudget": func(budget int) string {
			switch {
			case budget >= 1000000:
				return fmt.Sprintf("$%d million", budget/1000000)
			case budget >= 1000:
				return fmt.Sprintf("$%d thousand", budget/1000)
			default:
				return fmt.Sprintf("$%d", budget)
			}
		},
		"formatFullDate": func(date time.Time) string {
			return date.In(displayZone).Format("Jan 02, 2006")
		},
		"formatDateTime": func(date time.Time) string {
			return date.In(displayZone).Format("Jan 2, 2006 3:04 PM MST")
		},
		// formatStringDate formats a YYYY-MM-DD calendar date. It has no time zone, so it must not be converted to one.
		"formatStringDate": func(in string) string {
			if in == "" {
				return ""
			}

			date, err := time.Parse(time.DateOnly, in)
			if err != nil {
				rr.logger.Error("failed to parse date", slog.Any("error", err))
				return ""
			}

			return date.Format("Jan 02, 2006")
		},
	}
}

// fieldAria returns the ARIA attributes of a form field. The error message is only linked while the field is invalid,
// because screen readers also read linked text that is hidden. The IDs are not escaped, so they must be constants.
func fieldAria(invalid *bool, feedbackID string, helpIDs ...string) template.HTMLAttr {
	var attrs []string
	describedBy := helpIDs
	if invalid != nil && *invalid {
		attrs = append(attrs, `aria-invalid="true"`)
		describedBy = append([]string{feedbackID}, helpIDs...)
	}
	if len(describedBy) > 0 {
		attrs = append(attrs, `aria-describedby="`+strings.Join(describedBy, " ")+`"`)
	}
	return template.HTMLAttr(strings.Join(attrs, " "))
}

func (rr *Renderer) assetPath(path string) string {
	return rr.assetLoader.Path(path)
}

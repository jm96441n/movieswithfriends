package web

import (
	"context"
	"log/slog"
	"net/http"
)

const (
	FlashErrorKey = "error"
	// FlashFocusedErrorKey is for errors that get the focus when the page loads.
	FlashFocusedErrorKey = "focused_error"
	FlashInfoKey         = "info"
	FlashWarningKey      = "warn"
)

type contextKey string

const (
	IsAuthenticatedContextKey = contextKey("isAuthenticated")
	FullNameContextKey        = contextKey("fullName")
	EmailContextKey           = contextKey("email")
)

type BaseTemplateData struct {
	CurrentPagePath     string
	FocusedErrorFlashes []interface{}
	ErrorFlashes        []interface{}
	InfoFlashes         []interface{}
	WarningFlashes      []interface{}
	IsAuthenticated     bool
	FullName            string
	UserEmail           string
}

// LogValue implements slog.LogValuer so that logging the data of a page never exposes the name or email of the user. Types
// that embed BaseTemplateData inherit it, so their own fields, which can hold personal data too, are not logged either.
func (d BaseTemplateData) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("currentPagePath", d.CurrentPagePath),
		slog.Bool("isAuthenticated", d.IsAuthenticated),
	)
}

// NewBaseTemplateDataFactory creates a closure that generates BaseTemplateData.
// The returned function captures the sessionStore and uses it to create BaseTemplateData
// for each request.
func NewBaseTemplateDataFactory(sessionStore *SessionAccessor) func(*http.Request, http.ResponseWriter, string) BaseTemplateData {
	return func(r *http.Request, w http.ResponseWriter, path string) BaseTemplateData {
		authed := IsAuthenticated(r.Context())

		var (
			fullName string
			email    string
		)

		if authed {
			fullName = r.Context().Value(FullNameContextKey).(string)
			email = r.Context().Value(EmailContextKey).(string)
		}

		// Reading the messages removes them, so those that this response cannot show are left for the next page.
		var pending flashes
		if showsFlashMessages(r) {
			pending = sessionStore.getFlashes(r.Context(), r, w)
		}

		return BaseTemplateData{
			FocusedErrorFlashes: pending.focusedErrorFlashes,
			ErrorFlashes:        pending.errorFlashes,
			InfoFlashes:         pending.infoFlashes,
			WarningFlashes:      pending.warningFlashes,
			CurrentPagePath:     path,
			IsAuthenticated:     authed,
			FullName:            fullName,
			UserEmail:           email,
		}
	}
}

func IsAuthenticated(ctx context.Context) bool {
	isAuthenticated := ctx.Value(IsAuthenticatedContextKey)
	if isAuthenticated == nil {
		return false
	}
	return isAuthenticated.(bool)
}

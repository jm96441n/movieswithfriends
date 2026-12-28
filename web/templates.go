package web

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jm96441n/movieswithfriends/metrics"
)

const (
	FlashErrorKey   = "error"
	FlashInfoKey    = "info"
	FlashWarningKey = "warn"
)

type contextKey string

const (
	IsAuthenticatedContextKey = contextKey("isAuthenticated")
	FullNameContextKey        = contextKey("fullName")
	CurrentPartyIDContextKey  = contextKey("currentPartyID")
	EmailContextKey           = contextKey("email")
)

type BaseTemplateData struct {
	CurrentPagePath string
	ErrorFlashes    []interface{}
	InfoFlashes     []interface{}
	WarningFlashes  []interface{}
	IsAuthenticated bool
	CurrentYear     int
	FullName        string
	UserEmail       string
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
			ErrorFlashes:    pending.errorFlashes,
			InfoFlashes:     pending.infoFlashes,
			WarningFlashes:  pending.warningFlashes,
			CurrentPagePath: path,
			CurrentYear:     2025,
			IsAuthenticated: authed,
			FullName:        fullName,
			UserEmail:       email,
		}
	}
}

func IsAuthenticated(ctx context.Context) bool {
	ctx, span, _ := metrics.SpanFromContext(ctx, "isAuthenticated")
	defer span.End()
	isAuthenticated := ctx.Value(IsAuthenticatedContextKey)
	if isAuthenticated == nil {
		return false
	}
	return isAuthenticated.(bool)
}

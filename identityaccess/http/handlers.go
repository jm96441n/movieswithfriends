package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/services"
	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/web"
)

type flashMessager interface {
	SetErrorFlashMessage(w http.ResponseWriter, r *http.Request, msg string)
	SetFocusedErrorFlashMessage(w http.ResponseWriter, r *http.Request, msg string)
	SetInfoFlashMessage(w http.ResponseWriter, r *http.Request, msg string)
}

type renderer interface {
	Render(w http.ResponseWriter, r *http.Request, status int, page string, data interface{})
	RenderPartial(w http.ResponseWriter, r *http.Request, status int, page string, data interface{})
	ServerError(w http.ResponseWriter, r *http.Request, err error)
	ClientError(w http.ResponseWriter, r *http.Request, status int, message string)
}

type sessionStore interface {
	GetProfileIDFromSession(ctx context.Context, r *http.Request) (int, error)
	GetAccountIDFromSession(ctx context.Context, r *http.Request) (int, error)
	GetSessionVersionFromSession(ctx context.Context, r *http.Request) (int, error)
	GetSessionIDFromSession(ctx context.Context, r *http.Request) (string, error)
	SetProfileSessionValues(ctx context.Context, w http.ResponseWriter, r *http.Request, accountID, sessionVersion, profileID int, fullName, email string) error
	// TakeReturnPath returns the page to open after logging in, or an empty string, and forgets it.
	TakeReturnPath(w http.ResponseWriter, r *http.Request) string
	// ClearSession only affects this browser. Use Logout to end a session that is still valid.
	ClearSession(w http.ResponseWriter, r *http.Request) error
	Logout(w http.ResponseWriter, r *http.Request) error
	// RevokeSession ends a session that this browser no longer uses.
	RevokeSession(ctx context.Context, sessionID string) error
}

// Handlers holds all HTTP handlers for the identityaccess domain.
// It holds references to domain-specific services and dependencies.
type Handlers struct {
	renderer                 renderer
	flashMessager            flashMessager
	sessionStore             sessionStore
	newBaseTemplateData      func(*http.Request, http.ResponseWriter, string) web.BaseTemplateData
	profileService           *identityaccess.ProfileService
	profileAggregatorService *services.ProfileAggregatorService
	authenticator            *identityaccess.Authenticator
	telemetry                metrics.TelemetryProvider
	logger                   *slog.Logger

	// ClientIPHeader names the request header with the address of the client, which is used to limit failed logins and
	// signups. Without it they are not limited per client. Clients can evade the limits, or use up those of others, unless
	// a proxy that all requests pass sets the header itself. It must not change after the first request.
	ClientIPHeader string

	// SignUpTimeout limits how long a signup may take. Only tests change it, before the first request.
	SignUpTimeout time.Duration
}

// NewHandlers creates a new Handlers instance with the required dependencies.
func NewHandlers(
	renderer renderer,
	flashMessager flashMessager,
	sessionStore sessionStore,
	newBaseTemplateData func(*http.Request, http.ResponseWriter, string) web.BaseTemplateData,
	profileService *identityaccess.ProfileService,
	profileAggregatorService *services.ProfileAggregatorService,
	authenticator *identityaccess.Authenticator,
	telemetry metrics.TelemetryProvider,
	logger *slog.Logger,
) *Handlers {
	return &Handlers{
		renderer:                 renderer,
		flashMessager:            flashMessager,
		sessionStore:             sessionStore,
		newBaseTemplateData:      newBaseTemplateData,
		profileService:           profileService,
		profileAggregatorService: profileAggregatorService,
		authenticator:            authenticator,
		telemetry:                telemetry,
		logger:                   logger,
		SignUpTimeout:            defaultSignUpTimeout,
	}
}

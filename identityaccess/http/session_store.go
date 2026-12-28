package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/web"
)

const (
	// revocationMargin is how much longer a revocation is kept than a cookie signed at the time of the revocation. It covers
	// requests that were in flight at that time and sign the cookie afterwards, and differences between clocks.
	revocationMargin = 24 * time.Hour

	// revocationTimeout is well below the server's write timeout, so that the browser still gets the response with its
	// cleared or new cookie even if the database does not respond.
	revocationTimeout = 3 * time.Second
)

// ErrSessionNotRevoked means that this browser no longer uses the session, but copies of its cookie still work.
var ErrSessionNotRevoked = errors.New("session was not revoked")

type sessionRevoker interface {
	RevokeSession(ctx context.Context, logger *slog.Logger, sessionID string, expiresAt time.Time) error
}

// SessionStore keeps sessions in cookies, and remembers which ones were revoked so that copies of them stop working.
type SessionStore struct {
	*web.SessionAccessor
	revoker sessionRevoker
	logger  *slog.Logger
}

// NewSessionStore creates a SessionStore. All dependencies must be non-nil.
func NewSessionStore(accessor *web.SessionAccessor, revoker sessionRevoker, logger *slog.Logger) *SessionStore {
	return &SessionStore{SessionAccessor: accessor, revoker: revoker, logger: logger}
}

// Logout ends the session. It clears the cookie even when it returns ErrSessionNotRevoked. Logging out without a session,
// or more than once, is not an error.
func (s *SessionStore) Logout(w http.ResponseWriter, r *http.Request) error {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "identityaccess.http.SessionStore.Logout")
	defer span.End()

	// Clearing the session removes the ID.
	sessionID, err := s.GetSessionIDFromSession(ctx, r)
	hasID := err == nil

	if err := s.ClearSession(w, r); err != nil {
		return fmt.Errorf("failed to clear session: %w", err)
	}

	if !hasID {
		return nil
	}

	return s.RevokeSession(ctx, sessionID)
}

// RevokeSession makes copies of the session's cookie stop working. It does not clear the cookie in this browser. If it
// fails, it returns ErrSessionNotRevoked.
func (s *SessionStore) RevokeSession(ctx context.Context, sessionID string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "identityaccess.http.SessionStore.RevokeSession")
	defer span.End()

	// The session has to end even if the browser does not wait for the response.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revocationTimeout)
	defer cancel()

	expiresAt := time.Now().Add(web.SessionMaxAge + revocationMargin)
	if err := s.revoker.RevokeSession(ctx, s.logger, sessionID, expiresAt); err != nil {
		return fmt.Errorf("%w: %w", ErrSessionNotRevoked, err)
	}

	return nil
}

package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gorilla/sessions"
	"github.com/jm96441n/movieswithfriends/metrics"
)

// Session helper methods

const sessionName = "moviesWithFriendsCookie"

// SessionMaxAge is how long a session cookie works after it was last saved. Saving signs the cookie with the current time,
// so a session that is in use does not expire.
const SessionMaxAge = 30 * 24 * time.Hour

type SessionAccessor struct {
	sessionStore *sessions.CookieStore
	logger       *slog.Logger
}

type flashes struct {
	errorFlashes   []interface{}
	warningFlashes []interface{}
	infoFlashes    []interface{}
}

var (
	ErrFailedToGetProfileIDFromSession = errors.New("failed to get profile id from session")
	ErrFailedToGetPartyIDFromSession   = errors.New("failed to get current party id from session")
	ErrFailedToGetAccountIDFromSession = errors.New("failed to get accountl id from session")
	ErrFailedToGetSessionVersion       = errors.New("failed to get session version from session")
	ErrFailedToGetSessionID            = errors.New("failed to get session id from session")
)

// NewCookieStore returns the store backing the session cookie. The cookie is hidden from JavaScript and is not sent on
// cross-site form submissions.
func NewCookieStore(sessionKey []byte) *sessions.CookieStore {
	store := sessions.NewCookieStore(sessionKey)
	// Sets the age at which browsers drop the cookie and the age from which the server rejects it.
	store.MaxAge(int(SessionMaxAge.Seconds()))
	store.Options.HttpOnly = true
	store.Options.SameSite = http.SameSiteLaxMode

	return store
}

func NewSessionAccessor(sessionStore *sessions.CookieStore, logger *slog.Logger) *SessionAccessor {
	return &SessionAccessor{
		sessionStore: sessionStore,
		logger:       logger,
	}
}

func (s *SessionAccessor) getFlashes(ctx context.Context, r *http.Request, w http.ResponseWriter) flashes {
	session, err := s.sessionStore.Get(r, sessionName)
	var flashes flashes
	if err == nil {
		flashes.errorFlashes = session.Flashes(FlashErrorKey)
		flashes.warningFlashes = session.Flashes(FlashWarningKey)
		flashes.infoFlashes = session.Flashes(FlashInfoKey)
		session.Save(r, w)
	}
	return flashes
}

// getProfileIDFromSession retrieves the profile ID from the session.
func (s *SessionAccessor) GetProfileIDFromSession(ctx context.Context, r *http.Request) (int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "Handlers.getProfileIDFromSession")
	defer span.End()

	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		session, err = s.sessionStore.New(r, sessionName)
		if err != nil {
			s.logger.DebugContext(ctx, "failed to create new session")
			return 0, nil
		}
	}

	sessionProfileID := session.Values["profileID"]
	profileID, ok := sessionProfileID.(int)
	if !ok {
		return 0, ErrFailedToGetProfileIDFromSession
	}

	return profileID, nil
}

// ClearSession removes everything from the session, including pending flash messages. The cookie itself is kept so that
// flash messages set afterwards in the same request reach the next page. Copies of the old cookie keep working, so it is
// not enough to log a user out.
func (s *SessionAccessor) ClearSession(w http.ResponseWriter, r *http.Request) error {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "clearSession")
	defer span.End()

	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		// stale/undecodable cookie: Get returns a fresh session that replaces it
		s.logger.InfoContext(ctx, "could not decode existing session cookie, starting fresh session", slog.Any("error", err))
	}

	clear(session.Values)
	err = session.Save(r, w)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to save session", slog.Any("error", err))
		return err
	}
	return nil
}

func (s *SessionAccessor) GetAccountIDFromSession(ctx context.Context, r *http.Request) (int, error) {
	_, span, _ := metrics.SpanFromContext(ctx, "getAccountIDFromSession")
	defer span.End()

	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		session, err = s.sessionStore.New(r, sessionName)
		if err != nil {
			s.logger.DebugContext(ctx, "failed to create new session")
			return 0, nil
		}
	}

	sessionAccountID := session.Values["accountID"]
	accountID, ok := sessionAccountID.(int)
	if !ok {
		return 0, ErrFailedToGetAccountIDFromSession
	}

	return accountID, nil
}

// GetSessionVersionFromSession retrieves the account's session version at the time the session was created. Sessions from
// before versions were introduced do not have one.
func (s *SessionAccessor) GetSessionVersionFromSession(ctx context.Context, r *http.Request) (int, error) {
	_, span, _ := metrics.SpanFromContext(ctx, "getSessionVersionFromSession")
	defer span.End()

	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrFailedToGetSessionVersion, err)
	}

	sessionVersion, ok := session.Values["sessionVersion"].(int)
	if !ok {
		return 0, ErrFailedToGetSessionVersion
	}

	return sessionVersion, nil
}

// GetSessionIDFromSession retrieves the random ID of the login. It must not be logged. Sessions from before IDs were
// introduced do not have one.
func (s *SessionAccessor) GetSessionIDFromSession(ctx context.Context, r *http.Request) (string, error) {
	_, span, _ := metrics.SpanFromContext(ctx, "getSessionIDFromSession")
	defer span.End()

	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrFailedToGetSessionID, err)
	}

	sessionID, ok := session.Values["sessionID"].(string)
	if !ok || sessionID == "" {
		return "", ErrFailedToGetSessionID
	}

	return sessionID, nil
}

// SetProfileSessionValues logs the session in as the given profile, under a new session ID. The caller must log the
// error it returns.
func (s *SessionAccessor) SetProfileSessionValues(ctx context.Context, w http.ResponseWriter, r *http.Request, accountID int, sessionVersion int, profileID int, fullName string, email string) error {
	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		// stale/undecodable cookie: Get returns a fresh session we can still use
		s.logger.InfoContext(ctx, "could not decode existing session cookie, starting fresh session", slog.Any("error", err))
	}

	session.Values["sessionID"] = rand.Text()
	session.Values["accountID"] = accountID
	session.Values["sessionVersion"] = sessionVersion
	session.Values["profileID"] = profileID
	session.Values["fullName"] = fullName
	session.Values["email"] = email

	err = session.Save(r, w)
	if err != nil {
		return fmt.Errorf("failed to save session: %w", err)
	}
	return nil
}

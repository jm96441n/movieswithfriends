package identityaccess

import (
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess/store"
)

const (
	DummyPasswordHash = dummyPasswordHash
	MaxTrackedKeys    = maxTrackedKeys

	MaxPasswordCheckWait = maxPasswordCheckWait
)

// LoginAttempts gives tests access to loginAttempts.
type LoginAttempts struct {
	attempts loginAttempts
	limit    int
}

func NewLoginAttempts(limit int, now func() time.Time) *LoginAttempts {
	return &LoginAttempts{attempts: loginAttempts{now: now}, limit: limit}
}

// Start counts an attempt and returns a function that takes it back.
func (l *LoginAttempts) Start(key string) (takeBack func(), retryAfter time.Duration) {
	attempt, retryAfter := l.attempts.start(key, l.limit)
	return func() { l.attempts.takeBack(attempt) }, retryAfter
}

func (l *LoginAttempts) Clear(key string) { l.attempts.clear(key) }

// Tracked returns the number of keys in the table.
func (l *LoginAttempts) Tracked() int { return len(l.attempts.byKey) }

// NewAuthenticatorWithCompare returns an Authenticator that checks passwords with compare.
func NewAuthenticatorWithCompare(repo *store.ProfileRepository, compare func(hash []byte, password string) error) *Authenticator {
	return &Authenticator{ProfileRepository: repo, compare: compare}
}

// SetClock replaces the clock that failed logins, incorrect current passwords and signups are counted with.
func (a *Authenticator) SetClock(now func() time.Time) {
	a.attempts.now = now
	a.clientAttempts.now = now
	a.currentPasswordAttempts.now = now
	a.signupAttempts.now = now
}

// SetHash replaces the function that hashes new passwords.
func (a *Authenticator) SetHash(hash func(password string) ([]byte, error)) { a.hash = hash }

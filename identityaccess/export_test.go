package identityaccess

import (
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess/store"
)

const (
	DummyPasswordHash = dummyPasswordHash
	MaxTrackedEmails  = maxTrackedEmails
)

// LoginAttempts gives tests access to loginAttempts.
type LoginAttempts struct{ attempts loginAttempts }

func NewLoginAttempts(now func() time.Time) *LoginAttempts {
	return &LoginAttempts{attempts: loginAttempts{now: now}}
}

// Start counts an attempt and returns a function that takes it back.
func (l *LoginAttempts) Start(email string) (takeBack func(), retryAfter time.Duration) {
	attempt, retryAfter := l.attempts.start(email)
	return func() { l.attempts.takeBack(attempt) }, retryAfter
}

func (l *LoginAttempts) Clear(email string) { l.attempts.clear(email) }

// Tracked returns the number of emails in the table.
func (l *LoginAttempts) Tracked() int { return len(l.attempts.byEmail) }

// NewAuthenticatorWithCompare returns an Authenticator that checks passwords with compare.
func NewAuthenticatorWithCompare(repo *store.ProfileRepository, compare func(hash []byte, password string) error) *Authenticator {
	return &Authenticator{ProfileRepository: repo, compare: compare}
}

package identityaccess

import (
	"container/list"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync"
	"time"
)

const (
	// MaxFailedLogins is how many failed logins an email may have within FailedLoginWindow.
	MaxFailedLogins = 10
	// FailedLoginWindow is how long a failed login counts.
	FailedLoginWindow = 15 * time.Minute

	// maxTrackedEmails bounds the memory of loginAttempts to about 60 MB. Every email that stays tracked costs a
	// password check, so filling the table takes more than an hour of CPU time.
	maxTrackedEmails = 100_000
)

// TooManyFailedLoginsError is returned while an email has too many failed logins, whether or not it has an account.
type TooManyFailedLoginsError struct {
	// RetryAfter is how long further logins with the email are refused. It is always positive.
	RetryAfter time.Duration
}

func (e *TooManyFailedLoginsError) Error() string {
	return fmt.Sprintf("too many failed logins, retry after %s", e.RetryAfter)
}

// loginAttempts counts the failed logins of each email. The zero value is ready to use.
//
// The count is only in memory: a restart loses it, and every instance of the app has its own.
//
// When the table is full, a new email replaces the one whose last counted attempt is the oldest. This never refuses a
// login, and to reset the count of a chosen email an attacker needs attempts with maxTrackedEmails others. Replacing the
// email with the fewest failures instead would let two new emails reset each other once all others have more.
type loginAttempts struct {
	mu sync.Mutex
	// byEmail has the elements of recent. Its keys are hashes because an email in a request can be very long.
	byEmail map[emailHash]*list.Element
	// recent has an *emailAttempts for each email. An attempt moves its email to the front.
	recent list.List

	// now replaces time.Now in tests.
	now func() time.Time
}

type emailHash [sha256.Size]byte

type emailAttempts struct {
	email emailHash
	// times is never empty and has the oldest attempt first.
	times []time.Time
}

// loginAttempt identifies a counted attempt.
type loginAttempt struct {
	element *list.Element
	at      time.Time
}

// start counts an attempt with a normalized email as failed until it is taken back or the email is cleared. Counting it
// only after the password check would let parallel attempts exceed the limit. If the email has too many failures, start
// counts nothing and returns how long that will last.
func (l *loginAttempts) start(email string) (attempt loginAttempt, retryAfter time.Duration) {
	key := emailHash(sha256.Sum256([]byte(email)))

	l.mu.Lock()
	defer l.mu.Unlock()

	// Read under the lock, so that the attempts are counted in the order of their times.
	now := l.currentTime()
	l.removeExpired(now)

	element, tracked := l.byEmail[key]
	if !tracked {
		if len(l.byEmail) >= maxTrackedEmails {
			l.remove(l.recent.Back())
		}
		if l.byEmail == nil {
			l.byEmail = map[emailHash]*list.Element{}
		}
		element = l.recent.PushFront(&emailAttempts{email: key})
		l.byEmail[key] = element
	}

	attempts := element.Value.(*emailAttempts)
	attempts.times = slices.DeleteFunc(attempts.times, func(at time.Time) bool { return expired(at, now) })
	if len(attempts.times) >= MaxFailedLogins {
		return loginAttempt{}, attempts.times[0].Add(FailedLoginWindow).Sub(now)
	}

	attempts.times = append(attempts.times, now)
	l.recent.MoveToFront(element)
	return loginAttempt{element: element, at: now}, 0
}

// takeBack stops counting an attempt that did not check the password. It does nothing if the attempt no longer counts.
func (l *loginAttempts) takeBack(attempt loginAttempt) {
	l.mu.Lock()
	defer l.mu.Unlock()

	attempts := attempt.element.Value.(*emailAttempts)
	if l.byEmail[attempts.email] != attempt.element {
		return
	}

	// Attempts at the same time are interchangeable.
	i := slices.IndexFunc(attempts.times, attempt.at.Equal)
	if i < 0 {
		return
	}
	attempts.times = slices.Delete(attempts.times, i, i+1)
	if len(attempts.times) == 0 {
		l.remove(attempt.element)
	}
}

// clear forgets all attempts with a normalized email.
func (l *loginAttempts) clear(email string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if element, ok := l.byEmail[sha256.Sum256([]byte(email))]; ok {
		l.remove(element)
	}
}

// removeExpired removes the emails at the back whose attempts have all expired. An attempt that was taken back can leave
// its email further to the front than the remaining ones deserve, and then the email is removed later.
func (l *loginAttempts) removeExpired(now time.Time) {
	for element := l.recent.Back(); element != nil; element = l.recent.Back() {
		times := element.Value.(*emailAttempts).times
		if !expired(times[len(times)-1], now) {
			return
		}
		l.remove(element)
	}
}

func (l *loginAttempts) remove(element *list.Element) {
	l.recent.Remove(element)
	delete(l.byEmail, element.Value.(*emailAttempts).email)
}

func (l *loginAttempts) currentTime() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func expired(at, now time.Time) bool {
	return now.Sub(at) >= FailedLoginWindow
}

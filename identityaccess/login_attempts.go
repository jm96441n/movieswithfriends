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
	// MaxFailedLogins is how many failed logins an email may have within FailedLoginWindow. An account may have as many
	// incorrect current passwords in profile updates, which are counted separately.
	MaxFailedLogins = 10
	// MaxFailedLoginsPerClient is how many failed logins a client network may have within FailedLoginWindow. It is higher
	// than MaxFailedLogins because everybody in a household, an office or a mobile network can share an address.
	MaxFailedLoginsPerClient = 100
	// MaxSignupsPerClient is how many signups a client network may send within FailedLoginWindow, whether or not the email
	// is already in use. Signups with invalid fields do not count.
	MaxSignupsPerClient = 20
	// FailedLoginWindow is how long a failed login, an incorrect current password or a signup counts.
	FailedLoginWindow = 15 * time.Minute

	// maxTrackedKeys bounds the memory of a loginAttempts whose limit is MaxFailedLogins to about 60 MB. With a higher
	// limit a key can use more, but every attempt that stays counted costs a password check or hash, so filling the table
	// takes more than an hour of CPU time.
	maxTrackedKeys = 100_000
)

// TooManyFailedLoginsError is returned while an email or a client network has too many failed logins, whether or not the
// email has an account.
type TooManyFailedLoginsError struct {
	// RetryAfter is how long further logins with the email or from the network are refused. It is always positive.
	RetryAfter time.Duration
	// ByClient reports that the client network has too many failed logins, rather than the email.
	ByClient bool
}

func (e *TooManyFailedLoginsError) Error() string {
	return fmt.Sprintf("too many failed logins, retry after %s", e.RetryAfter)
}

// TooManyIncorrectPasswordsError is returned while an account has too many incorrect current passwords in profile updates,
// whether or not the current password is correct this time.
type TooManyIncorrectPasswordsError struct {
	// RetryAfter is how long further current passwords are refused. It is always positive.
	RetryAfter time.Duration
}

func (e *TooManyIncorrectPasswordsError) Error() string {
	return fmt.Sprintf("too many incorrect current passwords, retry after %s", e.RetryAfter)
}

// TooManySignupsError is returned while a client network has sent too many signups.
type TooManySignupsError struct {
	// RetryAfter is how long further signups from the network are refused. It is always positive.
	RetryAfter time.Duration
}

func (e *TooManySignupsError) Error() string {
	return fmt.Sprintf("too many signups, retry after %s", e.RetryAfter)
}

// loginAttempts counts the failed attempts of each key, such as the failed logins of an email or the incorrect current
// passwords of an account. For signups it also counts those that succeed. The zero value is ready to use.
//
// The count is only in memory: a restart loses it, and every instance of the app has its own.
//
// When the table is full, a new key replaces the one whose last counted attempt is the oldest. This never refuses an
// attempt, and to reset the count of a chosen key an attacker needs attempts with maxTrackedKeys others. Replacing the key
// with the fewest failures instead would let two new keys reset each other once all others have more.
type loginAttempts struct {
	mu sync.Mutex
	// byKey has the elements of recent. It uses hashes because an email in a request can be very long.
	byKey map[keyHash]*list.Element
	// recent has a *keyAttempts for each key. An attempt moves its key to the front.
	recent list.List

	// now replaces time.Now in tests.
	now func() time.Time
}

type keyHash [sha256.Size]byte

type keyAttempts struct {
	key keyHash
	// times is never empty and has the oldest attempt first.
	times []time.Time
}

// loginAttempt identifies a counted attempt. The zero value stands for none.
type loginAttempt struct {
	element *list.Element
	at      time.Time
}

// start counts an attempt as failed until it is taken back or its key is cleared. Counting it only after the password
// check would let parallel attempts exceed the limit. If the key already has as many failures as the limit, which must be
// the same in every call, start counts nothing and returns how long that will last.
func (l *loginAttempts) start(key string, limit int) (attempt loginAttempt, retryAfter time.Duration) {
	hash := keyHash(sha256.Sum256([]byte(key)))

	l.mu.Lock()
	defer l.mu.Unlock()

	// Read under the lock, so that the attempts are counted in the order of their times.
	now := l.currentTime()
	l.removeExpired(now)

	element, tracked := l.byKey[hash]
	if !tracked {
		if len(l.byKey) >= maxTrackedKeys {
			l.remove(l.recent.Back())
		}
		if l.byKey == nil {
			l.byKey = map[keyHash]*list.Element{}
		}
		element = l.recent.PushFront(&keyAttempts{key: hash})
		l.byKey[hash] = element
	}

	attempts := element.Value.(*keyAttempts)
	attempts.times = slices.DeleteFunc(attempts.times, func(at time.Time) bool { return expired(at, now) })
	if len(attempts.times) >= limit {
		return loginAttempt{}, attempts.times[0].Add(FailedLoginWindow).Sub(now)
	}

	attempts.times = append(attempts.times, now)
	l.recent.MoveToFront(element)
	return loginAttempt{element: element, at: now}, 0
}

// takeBack stops counting an attempt that did not fail. It does nothing if the attempt no longer counts.
func (l *loginAttempts) takeBack(attempt loginAttempt) {
	if attempt.element == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	attempts := attempt.element.Value.(*keyAttempts)
	if l.byKey[attempts.key] != attempt.element {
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

// clear forgets all attempts with a key.
func (l *loginAttempts) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if element, ok := l.byKey[sha256.Sum256([]byte(key))]; ok {
		l.remove(element)
	}
}

// removeExpired removes the keys at the back whose attempts have all expired. An attempt that was taken back can leave its
// key further to the front than the remaining ones deserve, and then the key is removed later.
func (l *loginAttempts) removeExpired(now time.Time) {
	for element := l.recent.Back(); element != nil; element = l.recent.Back() {
		times := element.Value.(*keyAttempts).times
		if !expired(times[len(times)-1], now) {
			return
		}
		l.remove(element)
	}
}

func (l *loginAttempts) remove(element *list.Element) {
	l.recent.Remove(element)
	delete(l.byKey, element.Value.(*keyAttempts).key)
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

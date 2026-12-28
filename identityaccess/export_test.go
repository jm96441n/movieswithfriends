package identityaccess

import "github.com/jm96441n/movieswithfriends/identityaccess/store"

const DummyPasswordHash = dummyPasswordHash

// NewAuthenticatorWithCompare returns an Authenticator that checks passwords with compare.
func NewAuthenticatorWithCompare(repo *store.ProfileRepository, compare func(hash []byte, password string) error) *Authenticator {
	return &Authenticator{ProfileRepository: repo, compare: compare}
}

package identityaccess

import (
	"regexp"
	"strings"
)

// emailSpace is what browsers strip from email inputs.
const emailSpace = " \t\n\v\f\r"

// emailFormat only catches obvious mistakes. It must accept everything that browsers accept in email inputs, which includes
// domains without a dot or with letters outside ASCII.
var emailFormat = regexp.MustCompile(`^[^@<>\pZ\p{Cc}]+@[^@<>\pZ\p{Cc}]+$`)

// NormalizeEmail returns the form in which emails are stored and compared: without surrounding whitespace and in
// lowercase.
//
// Only ASCII letters are lowercased, because Unicode has several rules for the others and Postgres picks one by
// collation. The constraints accounts_email_normalized and invitations_email_normalized follow the same rule as this
// function, so change them together.
func NormalizeEmail(email string) string {
	normalized := []byte(strings.Trim(email, emailSpace))
	for i, c := range normalized {
		if 'A' <= c && c <= 'Z' {
			normalized[i] = c + ('a' - 'A')
		}
	}
	return string(normalized)
}

// ValidateEmail checks an email returned by NormalizeEmail. It returns ErrEmptyEmail, ErrEmailTooLong or ErrEmailMalformed
// if no account may use it.
func ValidateEmail(email string) error {
	err := validateText(email, MaxEmailLength, ErrEmptyEmail, ErrEmailTooLong)
	if err != nil {
		return err
	}

	if !emailFormat.MatchString(email) {
		return ErrEmailMalformed
	}

	return nil
}

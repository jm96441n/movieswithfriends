package identityaccess

import "strings"

// emailSpace is what browsers strip from email inputs.
const emailSpace = " \t\n\v\f\r"

// NormalizeEmail returns the form in which emails are stored and compared: without surrounding whitespace and in
// lowercase.
//
// Only ASCII letters are lowercased, because Unicode has several rules for the others and Postgres picks one by
// collation. The accounts_email_normalized constraint follows the same rule as this function, so change them together.
func NormalizeEmail(email string) string {
	normalized := []byte(strings.Trim(email, emailSpace))
	for i, c := range normalized {
		if 'A' <= c && c <= 'Z' {
			normalized[i] = c + ('a' - 'A')
		}
	}
	return string(normalized)
}

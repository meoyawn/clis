package domain

import (
	"fmt"
	"regexp"
)

// Account names one YouTube sign-in. It picks both the sign-in file and the
// upload records, so channels never share either.
type Account struct{ value string }

var accountPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func NewAccount(value string) (Account, error) {
	if !accountPattern.MatchString(value) {
		return Account{}, fmt.Errorf("invalid account %q; expected lowercase letters, digits and hyphens", value)
	}
	return Account{value: value}, nil
}

func (a Account) String() string { return a.value }

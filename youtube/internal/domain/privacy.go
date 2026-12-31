package domain

import "fmt"

type Privacy struct{ value string }

const (
	privateValue  = "private"
	unlistedValue = "unlisted"
	publicValue   = "public"
)

var allowedPrivacies = [...]string{privateValue, unlistedValue, publicValue}

func PrivatePrivacy() Privacy  { return Privacy{value: privateValue} }
func UnlistedPrivacy() Privacy { return Privacy{value: unlistedValue} }
func PublicPrivacy() Privacy   { return Privacy{value: publicValue} }

func NewPrivacyFromValue(value string) (Privacy, error) {
	switch value {
	case privateValue:
		return PrivatePrivacy(), nil
	case unlistedValue:
		return UnlistedPrivacy(), nil
	case publicValue:
		return PublicPrivacy(), nil
	}
	return Privacy{}, fmt.Errorf("invalid privacy %q; expected one of %v", value, allowedPrivacies)
}

func (p Privacy) String() string { return p.value }

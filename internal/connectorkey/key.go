// Package connectorkey represents namespace overrides in the layout-30 connector name column.
package connectorkey

import (
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"
)

const prefix = "scoped:"
const scopeLength = 64
const maxLocalName = 128 - len(prefix) - scopeLength - 1

// ValidateName reserves Studio's physical-key prefix on public creation paths.
func ValidateName(name string) error {
	name = strings.TrimSpace(name)
	if len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
		return errors.New("connector names starting with scoped: are reserved")
	}
	return nil
}

// Local builds the physical key from the canonical namespace ID and the logical
// connector name. Callers retain the logical name in reader definitions.
func Local(scopeID, name string) (string, error) {
	if len(scopeID) != scopeLength || scopeID != strings.ToLower(scopeID) {
		return "", errors.New("invalid connector namespace ID")
	}
	if _, err := hex.DecodeString(scopeID); err != nil {
		return "", errors.New("invalid connector namespace ID")
	}
	if name == "" || name != strings.TrimSpace(name) || !utf8.ValidString(name) {
		return "", errors.New("invalid local connector name")
	}
	if err := ValidateName(name); err != nil {
		return "", err
	}
	if utf8.RuneCountInString(name) > maxLocalName {
		return "", errors.New("local connector names may contain at most 56 characters")
	}
	return prefix + scopeID + ":" + name, nil
}

// Logical returns the public name of a binding stored in the given namespace.
func Logical(scopeID, stored string) string {
	return strings.TrimPrefix(stored, prefix+scopeID+":")
}

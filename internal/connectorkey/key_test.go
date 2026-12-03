package connectorkey

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/viant/datly-studio/internal/namespaceaccess"
)

func TestLocalKeyBoundaries(t *testing.T) {
	scope := namespaceaccess.ID("owner", "east")
	name := strings.Repeat("界", 56)
	key, err := Local(scope, name)
	if err != nil || key != "scoped:"+scope+":"+name || utf8.RuneCountInString(key) != 128 {
		t.Fatalf("key %q, error %v", key, err)
	}
	for _, invalid := range []string{name + "a", "", " analytics", "SCOPED:analytics"} {
		if _, err := Local(scope, invalid); err == nil {
			t.Errorf("accepted invalid local name %q", invalid)
		}
	}
	if err := ValidateName(name + "a"); err != nil {
		t.Fatalf("local length restriction applied to global name: %v", err)
	}
}

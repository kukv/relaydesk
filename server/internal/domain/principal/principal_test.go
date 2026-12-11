package principal_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
)

func TestParseKind(t *testing.T) {
	for _, k := range []principal.Kind{principal.KindUser, principal.KindAgent} {
		got, err := principal.ParseKind(string(k))
		if err != nil || got != k {
			t.Errorf("ParseKind(%q) = %q, %v", k, got, err)
		}
	}
	if _, err := principal.ParseKind("bot"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

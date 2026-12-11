package color_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/color"
)

func TestColorNew(t *testing.T) {
	c, err := color.New("#1F6FEB")
	if err != nil || c.String() != "#1f6feb" {
		t.Errorf("New(#1F6FEB) = %q, %v, want #1f6feb", c.String(), err)
	}
	for _, raw := range []string{"1f6feb", "#1f6fe", "#gggggg", "#1f6feb0", ""} {
		if _, err := color.New(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("New(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

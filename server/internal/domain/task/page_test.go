package task_test

import (
	"encoding/base64"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

func TestNewPageSize(t *testing.T) {
	for _, n := range []int{-1, 0, 101} {
		if _, err := task.NewPageSize(n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewPageSize(%d) = %v, want ErrValidation", n, err)
		}
	}
	for _, n := range []int{1, 100} {
		s, err := task.NewPageSize(n)
		if err != nil || s.Int() != n {
			t.Errorf("NewPageSize(%d) = %d, %v", n, s.Int(), err)
		}
	}
}

func TestParseCursor(t *testing.T) {
	n, _ := task.NewNumber(42)
	want := task.CursorAfter(project.NewID(), n)
	got, err := task.ParseCursor(want.String())
	if err != nil || got != want {
		t.Fatalf("ParseCursor = %v, %v, want %v", got, err, want)
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	pid := want.Project().String()
	for _, raw := range []string{"", "%%%", enc("x"), enc("x:1"), enc(pid + ":0"), enc(pid + ":99999999999")} {
		if _, err := task.ParseCursor(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseCursor(%q) = %v, want ErrValidation", raw, err)
		}
	}
}

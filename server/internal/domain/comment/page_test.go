package comment_test

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
)

func TestParseCursor(t *testing.T) {
	want := comment.CursorBefore(time.Date(2026, 12, 24, 1, 2, 3, 456789000, time.UTC), comment.NewID())
	got, err := comment.ParseCursor(want.String())
	if err != nil || got != want {
		t.Fatalf("ParseCursor = %v, %v, want %v", got, err, want)
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	id := comment.NewID().String()
	for _, raw := range []string{"", "x", "!", enc("1"), enc("x:" + id), enc("0:" + id), enc("9223372036854775807:" + id), enc("1:x")} {
		if _, err := comment.ParseCursor(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseCursor(%q) = %v, want ErrValidation", raw, err)
		}
	}
}

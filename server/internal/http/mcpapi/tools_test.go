package mcpapi

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// 道具のエラーは REST(http/errors.go)と同じ言い分にし、内部のエラーの中身は出さない。
func TestToolError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: title is required", domain.ErrValidation), "validation failed: title is required"},
		{fmt.Errorf("%w: role", domain.ErrForbidden), "forbidden"},
		{fmt.Errorf("%w: task secret-key", domain.ErrNotFound), "not found"},
		{fmt.Errorf("%w: duplicate", domain.ErrConflict), "conflict"},
		{fmt.Errorf("%w: token", domain.ErrUnauthenticated), "invalid or missing token"},
		{errors.New("pq: connection refused to 10.0.0.1"), "internal error"},
	} {
		if got := toolError(context.Background(), "get_task", tc.err).Error(); got != tc.want {
			t.Errorf("toolError(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

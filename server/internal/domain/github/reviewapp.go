package github

import (
	"fmt"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// ReviewApp はエージェントがレビューを読んでよい GitHub App。UserID はその App がレビューを書くときの Bot の user.id で、
// App の ID ではない。Slug は画面に出す名前で、投稿者を比べるのには使わない。
type ReviewApp struct {
	UserID int64
	Slug   string
}

// ParseReviewAppSlug は App のスラッグ(github.com/apps/ の後ろの名前)を検証する。前後の空白を除き、ログイン名と同じ形。
func ParseReviewAppSlug(raw string) (string, error) {
	slug := strings.TrimSpace(raw)
	if !loginPattern.MatchString(slug) {
		return "", fmt.Errorf("%w: invalid github app slug", domain.ErrValidation)
	}
	return slug, nil
}

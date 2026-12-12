package github

import (
	"fmt"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// RepositoryChoice はプロジェクトに紐づけるリポジトリの選び方。Default は既定のリポジトリの印。
type RepositoryChoice struct {
	ID      RepositoryID
	Default bool
}

// ValidateProjectRepositories はプロジェクトに紐づけるリポジトリの選び方 choices を確かめる。空は通る。空でなければ
// 既定はちょうど 1 つ、同じ ID は 2 回入れられず、どの ID も available(そのワークスペースのリポジトリ)に含まれる。
// 外れれば ErrValidation。
func ValidateProjectRepositories(choices []RepositoryChoice, available []Repository) error {
	if len(choices) == 0 {
		return nil
	}
	known := make(map[RepositoryID]bool, len(available))
	for _, r := range available {
		known[r.ID] = true
	}
	seen := make(map[RepositoryID]bool, len(choices))
	defaults := 0
	for _, c := range choices {
		if seen[c.ID] {
			return fmt.Errorf("%w: repository %d is listed twice", domain.ErrValidation, c.ID)
		}
		seen[c.ID] = true
		if !known[c.ID] {
			return fmt.Errorf("%w: unknown repository %d", domain.ErrValidation, c.ID)
		}
		if c.Default {
			defaults++
		}
	}
	if defaults != 1 {
		return fmt.Errorf("%w: exactly one default repository is required, got %d", domain.ErrValidation, defaults)
	}
	return nil
}

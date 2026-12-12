package apprule

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Seeder はワークスペースに既定のルールを入れる。入れたことは既定のルールごとの印で記録し、印のあるワークスペースには
// 入れ直さない(利用者が消した既定のルールを復活させない)。
type Seeder struct {
	repo Repository
	tx   app.TxRunner
}

func NewSeeder(repo Repository, tx app.TxRunner) *Seeder {
	return &Seeder{repo: repo, tx: tx}
}

// WorkspaceCreated は新しいワークスペースに既定のルールを入れる。appworkspace.WorkspaceCreatedHook を満たし、
// ワークスペースを作る操作と同じトランザクションの中で呼ばれる。
func (s *Seeder) WorkspaceCreated(ctx context.Context, ws workspace.ID) error {
	for _, seed := range rule.DefaultRules(ws) {
		if _, err := s.repo.InsertSeed(ctx, ws, seed); err != nil {
			return err
		}
	}
	return nil
}

// Backfill は既定のルールごとに、印の無い既存のワークスペースにだけそのルールを入れる。ワークスペースごとに
// トランザクションを分ける。worker の起動時に呼ぶ。何度流しても、並行して流しても 1 件だけ入る。
func (s *Seeder) Backfill(ctx context.Context) error {
	for _, def := range rule.DefaultRules(workspace.ID{}) {
		missing, err := s.repo.WorkspacesMissingSeed(ctx, def.Key)
		if err != nil {
			return err
		}
		for _, ws := range missing {
			err := s.tx.InTx(ctx, func(ctx context.Context) error {
				for _, seed := range rule.DefaultRules(ws) {
					if seed.Key != def.Key {
						continue
					}
					if _, err := s.repo.InsertSeed(ctx, ws, seed); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

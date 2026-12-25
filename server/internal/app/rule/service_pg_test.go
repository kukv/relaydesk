package apprule_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
)

// どちらの層でも、上限の手前(95 件)から並行に作って、層のルールは上限の 100 件を超えない。入らなかった作成は
// ErrValidation。
func TestService_ConcurrentCreate_LayerLimit(t *testing.T) {
	const existing, creators = 95, 20
	tests := map[string]func(e enginePG) (create func() error, count func() (int, error)){
		"workspace": func(e enginePG) (func() error, func() (int, error)) {
			return func() error {
					_, err := e.rules.CreateWorkspaceRule(context.Background(), e.admin.ID, e.ws, doneInput(t))
					return err
				}, func() (int, error) {
					rs, err := e.rules.ListWorkspaceRules(context.Background(), e.admin.ID, e.ws)
					return len(rs), err
				}
		},
		"project": func(e enginePG) (func() error, func() (int, error)) {
			return func() error {
					_, err := e.rules.CreateProjectRule(context.Background(), e.owner.ID, e.ws, e.p.ID, doneInput(t))
					return err
				}, func() (int, error) {
					rs, err := e.rules.ListProjectRules(context.Background(), e.owner.ID, e.ws, e.p.ID)
					return len(rs), err
				}
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			create, count := setup(newEnginePG(t))
			// ワークスペースの層には既定のルールがすでに入っている。
			n, err := count()
			if err != nil {
				t.Fatal(err)
			}
			for ; n < existing; n++ {
				if err := create(); err != nil {
					t.Fatal(err)
				}
			}

			errs := make([]error, creators)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range creators {
				wg.Go(func() {
					<-start
					errs[i] = create()
				})
			}
			close(start)
			wg.Wait()

			for _, err := range errs {
				if err != nil && !errors.Is(err, domain.ErrValidation) {
					t.Errorf("create: %v, want nil or ErrValidation", err)
				}
			}
			if n, err := count(); err != nil || n != rule.MaxRulesPerLayer {
				t.Errorf("rules = %d, %v, want %d", n, err, rule.MaxRulesPerLayer)
			}
		})
	}
}

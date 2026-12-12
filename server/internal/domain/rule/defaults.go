package rule

import (
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// SeedCancelChildren は既定のルール 3(親タスクがキャンセルされたら子タスクもキャンセルにする)の印。
const SeedCancelChildren = "cancel_children"

// Seed は新しいワークスペースに入れる既定のルールと、入れたことを記録する印 Key。
type Seed struct {
	Key  string
	Rule Rule
}

// DefaultRules はワークスペース ws に入れる既定のルールを返す。どれもワークスペースの層の有効なルール。
func DefaultRules(ws workspace.ID) []Seed {
	name, _ := NewName("親タスクがキャンセルされたら子タスクもキャンセルにする")
	return []Seed{{
		Key: SeedCancelChildren,
		Rule: Rule{
			ID:          NewID(),
			WorkspaceID: ws,
			Scope:       WorkspaceScope(),
			Name:        name,
			Enabled:     true,
			Trigger:     Trigger{Kind: TriggerStatusChanged, To: ByCategory(status.CategoryCanceled), HasTo: true},
			Conditions:  []Condition{},
			Actions: []Action{{
				Kind:   ActionSetStatus,
				Target: TargetChildren,
				Status: ByCategory(status.CategoryCanceled),
			}},
		},
	}}
}

package rule

import (
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// 既定のルールの印。
const (
	// SeedCancelChildren は既定のルール 3(親タスクがキャンセルされたら子タスクもキャンセルにする)の印。
	SeedCancelChildren = "cancel_children"
	// SeedPullRequestOpened は既定のルール 1(PR が作られたらレビュー待ちにする)の印。
	SeedPullRequestOpened = "pull_request_opened"
	// SeedPullRequestMerged は既定のルール 2(PR がすべてマージされたら完了にする)の印。
	SeedPullRequestMerged = "pull_request_merged"
)

// Seed は新しいワークスペースに入れる既定のルールと、入れたことを記録する印 Key。
type Seed struct {
	Key  string
	Rule Rule
}

// DefaultRules はワークスペース ws に入れる既定のルールを返す。どれもワークスペースの層の有効なルール。並びは
// 3・1・2(既存のワークスペースには Backfill が 1・2 を後から末尾に足すので、新しいワークスペースも同じ並びにする)。
func DefaultRules(ws workspace.ID) []Seed {
	seed := func(key, rawName string, trigger Trigger, conds []Condition, action Action) Seed {
		name, _ := NewName(rawName)
		return Seed{Key: key, Rule: Rule{
			ID:          NewID(),
			WorkspaceID: ws,
			Scope:       WorkspaceScope(),
			Name:        name,
			Enabled:     true,
			Trigger:     trigger,
			Conditions:  conds,
			Actions:     []Action{action},
		}}
	}
	setStatus := func(target Target, c status.Category) Action {
		return Action{Kind: ActionSetStatus, Target: target, Status: ByCategory(c)}
	}
	return []Seed{
		seed(SeedCancelChildren, "親タスクがキャンセルされたら子タスクもキャンセルにする",
			Trigger{Kind: TriggerStatusChanged, To: ByCategory(status.CategoryCanceled), HasTo: true},
			[]Condition{}, setStatus(TargetChildren, status.CategoryCanceled)),
		seed(SeedPullRequestOpened, "PR が作られたらレビュー待ちにする",
			Trigger{Kind: TriggerPullRequestOpened},
			[]Condition{}, setStatus(TargetSelf, status.CategoryInReview)),
		seed(SeedPullRequestMerged, "PR がすべてマージされたら完了にする",
			Trigger{Kind: TriggerPullRequestMerged},
			[]Condition{{Kind: ConditionAllPullRequestsMerged}}, setStatus(TargetSelf, status.CategoryDone)),
	}
}

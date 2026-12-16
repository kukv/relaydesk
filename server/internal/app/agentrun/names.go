package appagentrun

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// NameResolver はメンションと書き手の表示名を引く(infra/db の NameResolver が満たす)。
//
// 読み取りのスコープの例外: 生のワークスペース ID を受ける。worker の Executor が、エージェントに渡すタスクとコメントの
// 本文のメンション(<@kind:id>)と書き手を表示名にするのと、Tools の submit_review が、GitHub に書くレビューの見出しに run の
// エージェントの表示名を入れるのと、Executor がレビューの流れのコメントに実装役とレビュー役の表示名を入れ、モデルの応答のメンションを
// 表示名にする(通知させない)ためだけに呼ぶ(worker は主体を持たずにスコープを作れない)。
// タスクとコメントは、呼ぶ前にエージェントのスコープ(apptask・appcomment の *AsAgent)で読んである。引く名前は
// ワークスペース ws のもの(人はそのメンバー、エージェントとチームはそのワークスペースのもの)だけ。
type NameResolver interface {
	// Names は ps の人・エージェントの表示名と、teams のチームの名前を返す。無いもの・ws のものでないものは map に入らない。
	Names(ctx context.Context, ws workspace.ID, ps []principal.Principal, teams []team.ID) (map[principal.Principal]string, map[team.ID]string, error)
}

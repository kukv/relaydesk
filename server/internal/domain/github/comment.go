package github

import (
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// CommentLink はコメントに載せるタスクと紐づけの種類。
type CommentLink struct {
	Key  task.Key
	Kind LinkKind
}

// LinkCommentHeading はプルリクエストに付けるコメントの見出し。PR にある relaydesk のコメントを、本文がこれで
// 始まるかで見分ける。
const LinkCommentHeading = "**relaydesk のタスク**"

// RenderLinkComment はプルリクエストに付けるコメントの文面を返す。タスクの題名は載せず、キーとリンクだけにする
// (公開リポジトリに題名が出ないように)。publicURL は relaydesk の公開 URL(末尾の / なし)。
func RenderLinkComment(publicURL string, ws workspace.ID, links []CommentLink) string {
	var b strings.Builder
	b.WriteString(LinkCommentHeading)
	if len(links) == 0 {
		b.WriteString("\n紐づいたタスクはありません")
		return b.String()
	}
	for _, l := range links {
		label := "閉じる"
		if l.Kind.IsRefs() {
			label = "参照"
		}
		b.WriteString("\n- [" + l.Key.String() + "](" + publicURL + "/w/" + ws.String() + "/tasks/" + l.Key.String() + ")(" + label + ")")
	}
	return b.String()
}

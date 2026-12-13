// Package comment はタスクへのコメントのドメインモデル。スレッドは 1 段で、削除は本文を消して印だけを残す。
package comment

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// MaxBodyLength はコメントの本文の上限(文字数)。
const MaxBodyLength = 20000

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid comment id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Body はコメントの本文(Markdown)。trim 後が空でなく、20000 文字以内。保存するのは trim 前の文字列。
type Body struct {
	v string
}

func NewBody(raw string) (Body, error) {
	if strings.TrimSpace(raw) == "" {
		return Body{}, fmt.Errorf("%w: comment body must not be empty", domain.ErrValidation)
	}
	if utf8.RuneCountInString(raw) > MaxBodyLength {
		return Body{}, fmt.Errorf("%w: comment body must be at most %d characters", domain.ErrValidation, MaxBodyLength)
	}
	return Body{v: raw}, nil
}

func (b Body) String() string {
	return b.v
}

// Comment はタスクへのコメント。返信は根のコメントだけを親にできる(1 段)。
// 削除済みのコメントは本文が空(Body のゼロ値)で Deleted が立つ。EditedAt のゼロ値は未編集。
// 作者は人・エージェント(Author)かルール(Rule)のどちらか一方で、ルールのコメントは Author がゼロ値。
type Comment struct {
	ID          ID
	WorkspaceID workspace.ID
	TaskID      task.ID
	ParentID    ID
	HasParent   bool
	Author      principal.Principal
	Rule        uuid.UUID
	Body        Body
	Deleted     bool
	EditedAt    time.Time
}

// Create はタスクにコメントを書く。PermTaskWrite が要り、t が ps のプロジェクトのタスクでなければ ErrNotFound。
// hasParent なら parent は同じタスクのコメント(違えば unknown comment)で、parent が返信ならその根を親にする。
func Create(ps access.ProjectScope, t task.Task, parent Comment, hasParent bool, body Body) (Comment, error) {
	if uuid.UUID(t.ProjectID) != ps.ProjectID() || uuid.UUID(t.WorkspaceID) != ps.Workspace().WorkspaceID() {
		return Comment{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return Comment{}, err
	}
	c := Comment{
		ID:          NewID(),
		WorkspaceID: t.WorkspaceID,
		TaskID:      t.ID,
		Author:      ps.Workspace().Principal(),
		Body:        body,
	}
	if hasParent {
		if parent.TaskID != t.ID || parent.WorkspaceID != t.WorkspaceID {
			return Comment{}, fmt.Errorf("%w: unknown comment", domain.ErrValidation)
		}
		c.HasParent = true
		c.ParentID = parent.ID
		if parent.HasParent {
			c.ParentID = parent.ParentID
		}
	}
	return c, nil
}

// PostByAgent はエージェントがタスク t に書く根のコメントを作る。書き手はスコープの主体(エージェント)で、権限と
// タスクの判定は Create と同じ。スコープの主体がエージェントでなければ(人・自動化)ErrValidation。
func PostByAgent(ps access.ProjectScope, t task.Task, body Body) (Comment, error) {
	if !ps.Workspace().Principal().Kind.IsAgent() {
		return Comment{}, fmt.Errorf("%w: author must be an agent", domain.ErrValidation)
	}
	return Create(ps, t, Comment{}, false, body)
}

// PostByRule はルール rule がタスク t に書く根のコメントを作る。権限はルールの実行側(自動化のスコープ)で確かめる。
func PostByRule(ws workspace.ID, t task.ID, rule uuid.UUID, body Body) Comment {
	return Comment{ID: NewID(), WorkspaceID: ws, TaskID: t, Rule: rule, Body: body}
}

// ByRule はルールが書いたコメントかを返す。
func (c Comment) ByRule() bool { return c.Rule != uuid.Nil }

// requireAuthor は削除済み(ErrNotFound)、ルールのコメント・本人でない・PermTaskWrite が無い(ErrForbidden)を、
// この順で判定する。ルールのコメントは誰も変えられない(自動化のスコープも主体を持たないので、先に弾く)。
func (c Comment) requireAuthor(ps access.ProjectScope) error {
	if c.Deleted {
		return fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	if c.ByRule() {
		return fmt.Errorf("%w: a rule's comment cannot be changed", domain.ErrForbidden)
	}
	if c.Author != ps.Workspace().Principal() {
		return fmt.Errorf("%w: only the author can change a comment", domain.ErrForbidden)
	}
	return ps.Require(access.PermTaskWrite)
}

// Edit は本文を差し替え、編集日時を now にする。本人だけができる。
func (c Comment) Edit(ps access.ProjectScope, body Body, now time.Time) (Comment, error) {
	if err := c.requireAuthor(ps); err != nil {
		return Comment{}, err
	}
	c.Body = body
	c.EditedAt = now
	return c, nil
}

// Delete は本文を空にして削除済みにする(返信の並びを崩さないよう行は残す)。本人だけができる。
func (c Comment) Delete(ps access.ProjectScope) (Comment, error) {
	if err := c.requireAuthor(ps); err != nil {
		return Comment{}, err
	}
	c.Body = Body{}
	c.Deleted = true
	return c, nil
}

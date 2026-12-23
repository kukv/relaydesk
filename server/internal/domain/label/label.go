// Package label はワークスペースのラベルのドメインモデル。ラベルはタスクに付ける名前と色で、
// ワークスペースの管理者だけが管理する。名前の一意性(ワークスペースの中)は保存先が守る。
package label

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const maxNameLength = 50

// MaxPerWorkspace は 1 つのワークスペースのラベルの上限。
const MaxPerWorkspace = 500

// CheckCount は、すでに existing 件あるワークスペースにラベルをもう 1 件足せるかを確かめる。上限に達していれば
// ErrValidation。数えるのは保存先で、同時の作成は直列にしないので、同時に作った分だけ上限を超えることがある。
func CheckCount(existing int) error {
	if existing >= MaxPerWorkspace {
		// web の limitMessage.ts がこのエラーの文言を見ている。変えるときは両方を直す。
		return fmt.Errorf("%w: a workspace can have at most %d labels", domain.ErrValidation, MaxPerWorkspace)
	}
	return nil
}

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid label id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Name はラベルの名前。trim 後 1〜50 文字。ワークスペースの中での一意性は保存先が守る。
type Name struct {
	v string
}

func NewName(raw string) (Name, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxNameLength {
		return Name{}, fmt.Errorf("%w: label name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return Name{v: v}, nil
}

func (n Name) String() string {
	return n.v
}

type Label struct {
	ID          ID
	WorkspaceID workspace.ID
	Name        Name
	Color       color.Color
}

// Create はスコープのワークスペースにラベルを作る。PermWorkspaceConfigure が要る。
func Create(scope access.WorkspaceScope, name Name, c color.Color) (Label, error) {
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return Label{}, err
	}
	return Label{ID: NewID(), WorkspaceID: workspace.ID(scope.WorkspaceID()), Name: name, Color: c}, nil
}

// Update は名前と色を変えたコピーを返す。PermWorkspaceConfigure が要る。
func (l Label) Update(scope access.WorkspaceScope, name Name, c color.Color) (Label, error) {
	if err := l.require(scope); err != nil {
		return Label{}, err
	}
	l.Name, l.Color = name, c
	return l, nil
}

// CanDelete は削除してよいかを確かめる。PermWorkspaceConfigure が要る。
func (l Label) CanDelete(scope access.WorkspaceScope) error {
	return l.require(scope)
}

// require はスコープが同じワークスペースのものかと権限を確かめる。別のワークスペースは存在を漏らさないよう ErrNotFound。
func (l Label) require(scope access.WorkspaceScope) error {
	if uuid.UUID(l.WorkspaceID) != scope.WorkspaceID() {
		return fmt.Errorf("%w: label", domain.ErrNotFound)
	}
	return scope.Require(access.PermWorkspaceConfigure)
}

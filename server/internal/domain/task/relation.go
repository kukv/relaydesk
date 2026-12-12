package task

import (
	"bytes"
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type RelationID uuid.UUID

// NewRelationID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewRelationID() RelationID {
	return RelationID(uuid.Must(uuid.NewV7()))
}

func ParseRelationID(raw string) (RelationID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return RelationID{}, fmt.Errorf("%w: invalid relation id", domain.ErrValidation)
	}
	return RelationID(u), nil
}

func (id RelationID) String() string {
	return uuid.UUID(id).String()
}

// RelationKind は関連の種類。duplicate は From が To の重複、blocks は From が To をブロックする、related は向きなし、cloned は From が To の複製。
type RelationKind string

const (
	RelationDuplicate RelationKind = "duplicate"
	RelationBlocks    RelationKind = "blocks"
	RelationRelated   RelationKind = "related"
	RelationCloned    RelationKind = "cloned"
)

func ParseRelationKind(raw string) (RelationKind, error) {
	switch k := RelationKind(raw); k {
	case RelationDuplicate, RelationBlocks, RelationRelated, RelationCloned:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid relation kind %q", domain.ErrValidation, raw)
}

func (k RelationKind) IsDuplicate() bool { return k == RelationDuplicate }
func (k RelationKind) IsBlocks() bool    { return k == RelationBlocks }
func (k RelationKind) IsRelated() bool   { return k == RelationRelated }
func (k RelationKind) IsCloned() bool    { return k == RelationCloned }

// Relation は同じワークスペースの 2 つのタスクの関連。プロジェクトをまたいでよい。相手のタスクは ID だけで指す。
type Relation struct {
	ID          RelationID
	WorkspaceID workspace.ID
	From        ID
	To          ID
	Kind        RelationKind
}

// Relate は from から to への関連を作る。ps は from のプロジェクトのスコープで、PermTaskWrite が要る。自分自身との
// 関連は ErrValidation、別のワークスペースのタスクは存在しない ID と区別しないよう unknown task。related は向きが
// 無いので、同じ組を 1 つにまとめられるよう From < To に並べ替える。cloned は複製(Clone)だけが作るので ErrValidation。
func Relate(ps access.ProjectScope, from Task, to Task, kind RelationKind) (Relation, error) {
	if err := from.requireWrite(ps); err != nil {
		return Relation{}, err
	}
	if kind.IsCloned() {
		return Relation{}, fmt.Errorf("%w: cloned relations are created only by cloning", domain.ErrValidation)
	}
	return newRelation(from, to, kind)
}

// newRelation は権限を確かめずに from から to への関連を作る。呼び出し元が from への PermTaskWrite を確かめておく。
func newRelation(from Task, to Task, kind RelationKind) (Relation, error) {
	if to.WorkspaceID != from.WorkspaceID {
		return Relation{}, fmt.Errorf("%w: unknown task", domain.ErrValidation)
	}
	if to.ID == from.ID {
		return Relation{}, fmt.Errorf("%w: a task cannot be related to itself", domain.ErrValidation)
	}
	r := Relation{ID: NewRelationID(), WorkspaceID: from.WorkspaceID, From: from.ID, To: to.ID, Kind: kind}
	if kind.IsRelated() && bytes.Compare(r.From[:], r.To[:]) > 0 {
		r.From, r.To = r.To, r.From
	}
	return r, nil
}

// CounterpartOf は id のタスクから見た相手のタスクと、id が From 側(outgoing)かを返す。
func (r Relation) CounterpartOf(id ID) (other ID, outgoing bool) {
	if r.From == id {
		return r.To, true
	}
	return r.From, false
}

// MarkDuplicate はステータスを重複扱いの s に変えたコピーと、of の重複であることを表す関連を返す。s が重複扱いで
// なければ ErrValidation、of が自分自身なら ErrValidation。
func (t Task) MarkDuplicate(ps access.ProjectScope, s status.Status, of Task) (Task, Relation, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, Relation{}, err
	}
	if !s.Duplicate {
		return Task{}, Relation{}, fmt.Errorf("%w: the original task requires a duplicate status", domain.ErrValidation)
	}
	if err := t.checkStatus(s); err != nil {
		return Task{}, Relation{}, err
	}
	r, err := Relate(ps, t, of, RelationDuplicate)
	if err != nil {
		return Task{}, Relation{}, err
	}
	t.StatusID = s.ID
	return t, r, nil
}

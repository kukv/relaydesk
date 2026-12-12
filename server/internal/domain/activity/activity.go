// Package activity はタスクの履歴のドメインモデル。履歴の行は相手のタスクを ID だけで指し、
// 相手のキーやタイトルを写さない(読むときに閲覧者が見られるものだけを返す)。
// task パッケージがこのパッケージを使うので、ここから task を import しない(タスクの ID は uuid.UUID で持つ)。
package activity

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid activity id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// ActorKind は変更の行為者の種類。人・エージェント・自動化ルール・GitHub 連携。
type ActorKind string

const (
	ActorUser   ActorKind = "user"
	ActorAgent  ActorKind = "agent"
	ActorRule   ActorKind = "rule"
	ActorGitHub ActorKind = "github"
)

func ParseActorKind(raw string) (ActorKind, error) {
	switch k := ActorKind(raw); k {
	case ActorUser, ActorAgent, ActorRule, ActorGitHub:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid actor kind %q", domain.ErrValidation, raw)
}

func (k ActorKind) IsUser() bool   { return k == ActorUser }
func (k ActorKind) IsAgent() bool  { return k == ActorAgent }
func (k ActorKind) IsRule() bool   { return k == ActorRule }
func (k ActorKind) IsGitHub() bool { return k == ActorGitHub }

// Actor は変更の行為者。Principal は人・エージェントのとき、OnBehalfOf はエージェントに依頼した人のとき、
// RuleID は自動化ルールのときだけ意味を持つ。
type Actor struct {
	Kind       ActorKind
	Principal  principal.Principal
	OnBehalfOf principal.Principal
	RuleID     uuid.UUID
}

// ByPrincipal は p 本人による変更の行為者を返す。人なら user、エージェントなら agent。
func ByPrincipal(p principal.Principal) Actor {
	if p.Kind.IsAgent() {
		return Actor{Kind: ActorAgent, Principal: p}
	}
	return Actor{Kind: ActorUser, Principal: p}
}

// ByAgent はエージェント agent が requester の依頼で行った変更の行為者を返す。agent がエージェントでない・
// requester が無いときは ErrValidation。
func ByAgent(agent, requester principal.Principal) (Actor, error) {
	if !agent.Kind.IsAgent() {
		return Actor{}, fmt.Errorf("%w: actor must be an agent", domain.ErrValidation)
	}
	if (!requester.Kind.IsUser() && !requester.Kind.IsAgent()) || requester.ID == uuid.Nil {
		return Actor{}, fmt.Errorf("%w: agent action requires a requester", domain.ErrValidation)
	}
	return Actor{Kind: ActorAgent, Principal: agent, OnBehalfOf: requester}, nil
}

// ByRule は自動化ルール id による変更の行為者を返す。
func ByRule(id uuid.UUID) Actor {
	return Actor{Kind: ActorRule, RuleID: id}
}

// ByGitHub は GitHub 連携による変更の行為者を返す。
func ByGitHub() Actor {
	return Actor{Kind: ActorGitHub}
}

// Field は変更されたタスクの項目。カスタムプロパティは PropertyField が作る property:<定義の ID>。
type Field string

const (
	FieldTitle     Field = "title"
	FieldBody      Field = "body"
	FieldStatus    Field = "status"
	FieldStartDate Field = "start_date"
	FieldDueDate   Field = "due_date"
	FieldLabels    Field = "labels"
	FieldAssignees Field = "assignees"
	FieldMilestone Field = "milestone"
	FieldParent    Field = "parent"
	FieldProject   Field = "project"
	FieldNumber    Field = "number"
)

const propertyPrefix = "property:"

var fields = []Field{FieldTitle, FieldBody, FieldStatus, FieldStartDate, FieldDueDate, FieldLabels, FieldAssignees, FieldMilestone, FieldParent, FieldProject, FieldNumber}

// PropertyField はプロパティ定義 id の値の項目を返す。
func PropertyField(id uuid.UUID) Field {
	return Field(propertyPrefix + id.String())
}

// ParseField は保存先の文字列を検証して項目に戻す。
func ParseField(raw string) (Field, error) {
	if slices.Contains(fields, Field(raw)) {
		return Field(raw), nil
	}
	if rest, ok := strings.CutPrefix(raw, propertyPrefix); ok {
		if id, err := uuid.Parse(rest); err == nil {
			return PropertyField(id), nil
		}
	}
	return "", fmt.Errorf("%w: invalid activity field %q", domain.ErrValidation, raw)
}

// Change は 1 つの項目の変更。From と To は ID か、タイトル・本文・日付などそのタスク自身の値の JSON で、
// 無い値は null。相手のタスクのタイトルやキーは入れない。
type Change struct {
	Field    Field
	From, To json.RawMessage
}

// EntryKind は履歴の行の種類。
type EntryKind string

const (
	EntryCreated         EntryKind = "created"
	EntryUpdated         EntryKind = "updated"
	EntryMoved           EntryKind = "moved"
	EntryRelationAdded   EntryKind = "relation_added"
	EntryRelationRemoved EntryKind = "relation_removed"
	// プルリクエストの紐づけ・外し。行は Entry.PullRequest を持つ。
	EntryPullRequestLinked   EntryKind = "pull_request_linked"
	EntryPullRequestUnlinked EntryKind = "pull_request_unlinked"
)

func ParseEntryKind(raw string) (EntryKind, error) {
	switch k := EntryKind(raw); k {
	case EntryCreated, EntryUpdated, EntryMoved, EntryRelationAdded, EntryRelationRemoved,
		EntryPullRequestLinked, EntryPullRequestUnlinked:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid activity kind %q", domain.ErrValidation, raw)
}

func (k EntryKind) IsCreated() bool             { return k == EntryCreated }
func (k EntryKind) IsUpdated() bool             { return k == EntryUpdated }
func (k EntryKind) IsMoved() bool               { return k == EntryMoved }
func (k EntryKind) IsRelationAdded() bool       { return k == EntryRelationAdded }
func (k EntryKind) IsRelationRemoved() bool     { return k == EntryRelationRemoved }
func (k EntryKind) IsPullRequestLinked() bool   { return k == EntryPullRequestLinked }
func (k EntryKind) IsPullRequestUnlinked() bool { return k == EntryPullRequestUnlinked }

// PullRequestRef は紐づけ・外しの履歴が指すプルリクエスト(owner/repo の名前・番号・URL)。履歴を読むときに
// プルリクエストの行が消えていても出せるよう、値で持つ。
type PullRequestRef struct {
	Repository string
	Number     int
	URL        string
}

// Entry はタスク TaskID の履歴の 1 行。RelatedTaskID は関連の追加・削除のときの相手のタスクの ID だけを持つ。
// PullRequest はプルリクエストの紐づけ・外しのときだけ持つ。
type Entry struct {
	ID            ID
	TaskID        uuid.UUID
	Kind          EntryKind
	Actor         Actor
	Changes       []Change
	RelatedTaskID uuid.UUID
	PullRequest   PullRequestRef
	At            time.Time
}

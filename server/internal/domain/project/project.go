// Package project はワークスペースの中のプロジェクトのドメインモデル。プロジェクトはタスクの入れ物で、
// オーナーと参加者(人・チーム)、公開範囲、AI 用のコンテキストを持つ。
package project

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	maxNameLength        = 100
	maxDescriptionLength = 2000
	maxContextLength     = 100000
)

var keyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid project id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Key はタスク ID の接頭辞(TM-42 の TM)。英大文字で始まる英大文字・数字 2〜10 文字。
// 小文字を大文字に直さない。ワークスペースの中での一意性は保存先が守り、作成後は変えられない。
type Key struct {
	v string
}

func NewKey(raw string) (Key, error) {
	if !keyPattern.MatchString(raw) {
		return Key{}, fmt.Errorf("%w: project key must match %s", domain.ErrValidation, keyPattern)
	}
	return Key{v: raw}, nil
}

func (k Key) String() string {
	return k.v
}

// Name はプロジェクトの名前。trim 後 1〜100 文字。
type Name struct {
	v string
}

func NewName(raw string) (Name, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxNameLength {
		return Name{}, fmt.Errorf("%w: project name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return Name{v: v}, nil
}

func (n Name) String() string {
	return n.v
}

// Description はプロジェクトの説明。0〜2000 文字。
type Description struct {
	v string
}

func NewDescription(raw string) (Description, error) {
	if utf8.RuneCountInString(raw) > maxDescriptionLength {
		return Description{}, fmt.Errorf("%w: project description must be at most %d characters", domain.ErrValidation, maxDescriptionLength)
	}
	return Description{v: raw}, nil
}

func (d Description) String() string {
	return d.v
}

// Context は AI のエージェント向けのプロジェクトの方針文書(Markdown)。0〜100000 文字。
type Context struct {
	v string
}

func NewContext(raw string) (Context, error) {
	if utf8.RuneCountInString(raw) > maxContextLength {
		return Context{}, fmt.Errorf("%w: project context must be at most %d characters", domain.ErrValidation, maxContextLength)
	}
	return Context{v: raw}, nil
}

func (c Context) String() string {
	return c.v
}

// Status はプロジェクトの状態。マイルストーンも同じ値を使う。
type Status string

const (
	StatusNotStarted Status = "not_started"
	StatusInProgress Status = "in_progress"
	StatusDone       Status = "done"
	StatusCanceled   Status = "canceled"
)

func ParseStatus(raw string) (Status, error) {
	switch s := Status(raw); s {
	case StatusNotStarted, StatusInProgress, StatusDone, StatusCanceled:
		return s, nil
	}
	return "", fmt.Errorf("%w: invalid project status %q", domain.ErrValidation, raw)
}

func (s Status) IsNotStarted() bool { return s == StatusNotStarted }
func (s Status) IsInProgress() bool { return s == StatusInProgress }
func (s Status) IsDone() bool       { return s == StatusDone }
func (s Status) IsCanceled() bool   { return s == StatusCanceled }

// Visibility はプロジェクトの公開範囲。公開はワークスペースの全メンバーが、非公開は参加者だけが見られる。
type Visibility string

const (
	VisibilityPublic  Visibility = "public"
	VisibilityPrivate Visibility = "private"
)

func ParseVisibility(raw string) (Visibility, error) {
	switch v := Visibility(raw); v {
	case VisibilityPublic, VisibilityPrivate:
		return v, nil
	}
	return "", fmt.Errorf("%w: invalid project visibility %q", domain.ErrValidation, raw)
}

func (v Visibility) IsPublic() bool  { return v == VisibilityPublic }
func (v Visibility) IsPrivate() bool { return v == VisibilityPrivate }

// Project はワークスペースの中のタスクの入れ物。オーナーは常に人の参加者でもある。
type Project struct {
	ID           ID
	WorkspaceID  workspace.ID
	Key          Key
	Name         Name
	Description  Description
	Period       calendar.Period
	Status       Status
	Visibility   Visibility
	Owner        user.ID
	Participants []Participant
	Context      Context
	// ArchivedAt はアーカイブした日時。nil なら未アーカイブ。
	ArchivedAt *time.Time
}

// Create はスコープのワークスペースにプロジェクトを作る。PermProjectCreate が要り、作成者(人だけ)が
// オーナーと人の参加者になる。状態は not_started から始める。
func Create(scope access.WorkspaceScope, key Key, name Name, desc Description, period calendar.Period, vis Visibility) (Project, error) {
	if err := scope.Require(access.PermProjectCreate); err != nil {
		return Project{}, err
	}
	who := scope.Principal()
	if !who.Kind.IsUser() {
		return Project{}, fmt.Errorf("%w: only a user can create a project", domain.ErrForbidden)
	}
	return Project{
		ID:           NewID(),
		WorkspaceID:  workspace.ID(scope.WorkspaceID()),
		Key:          key,
		Name:         name,
		Description:  desc,
		Period:       period,
		Status:       StatusNotStarted,
		Visibility:   vis,
		Owner:        user.ID(who.ID),
		Participants: []Participant{{Kind: ParticipantUser, ID: who.ID}},
	}, nil
}

// RoleFor はスコープの行為者のこのプロジェクトでの実効ロールを返す。myTeams は行為者が属するチーム。
// false なら見えない(別のワークスペース、または非公開で参加者でも参加チームのメンバーでもない。
// ワークスペース管理者も例外にしない)。見えるなら、オーナー → owner(ワークスペースの Viewer でも)、
// ワークスペースの Viewer → viewer、ワークスペース管理者 → owner、それ以外 → participant。
// オーナーを先に判定し、管理できる人がいないプロジェクトを作らない。
func (p Project) RoleFor(scope access.WorkspaceScope, myTeams []team.ID) (access.ProjectRole, bool) {
	if scope.WorkspaceID() != uuid.UUID(p.WorkspaceID) {
		return "", false
	}
	who := scope.Principal()
	if !p.VisibleTo(who, myTeams) {
		return "", false
	}
	wsRole := scope.Role()
	switch {
	case p.Owner.Principal() == who:
		return access.ProjectRoleOwner, true
	case wsRole.IsViewer():
		return access.ProjectRoleViewer, true
	case wsRole.IsAdmin():
		return access.ProjectRoleOwner, true
	default:
		return access.ProjectRoleParticipant, true
	}
}

// Update は名前・説明・期間・状態・公開範囲を変えたコピーを返す。PermProjectManage が要る。
func (p Project) Update(ps access.ProjectScope, name Name, desc Description, period calendar.Period, status Status, vis Visibility) (Project, error) {
	if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	p.Name, p.Description, p.Period, p.Status, p.Visibility = name, desc, period, status, vis
	return p, nil
}

// TransferOwner はオーナーを to に移したコピーを返す。PermProjectManage が要る。to はワークスペースの
// メンバーでなければ ErrValidation で、人の参加者でなければ参加者にも入れる。元のオーナーは参加者に残る。
func (p Project) TransferOwner(ps access.ProjectScope, to user.ID, toIsWorkspaceMember bool) (Project, error) {
	if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	if !toIsWorkspaceMember {
		return Project{}, fmt.Errorf("%w: unknown user", domain.ErrValidation)
	}
	p.Owner = to
	if !p.hasUser(to) {
		p.Participants = append(slices.Clone(p.Participants), Participant{Kind: ParticipantUser, ID: uuid.UUID(to)})
	}
	return p, nil
}

// Archive はアーカイブしたコピーを返す。PermProjectManage が要る。すでにアーカイブ済みなら日時を変えない。
func (p Project) Archive(ps access.ProjectScope, now time.Time) (Project, error) {
	if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	if p.IsArchived() {
		return p, nil
	}
	p.ArchivedAt = &now
	return p, nil
}

// Unarchive はアーカイブを解いたコピーを返す。PermProjectManage が要る。未アーカイブなら何もしない。
func (p Project) Unarchive(ps access.ProjectScope) (Project, error) {
	if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	p.ArchivedAt = nil
	return p, nil
}

// IsArchived はアーカイブ済みかを返す。
func (p Project) IsArchived() bool {
	return p.ArchivedAt != nil
}

// AddParticipant は x を参加者に加えたコピーを返す。PermProjectManage が要る。exists は、人ならワークスペースの
// メンバーか、チームならワークスペースのチームか、エージェントならワークスペースのエージェントかで、false なら
// ErrValidation(エージェントは unknown agent)。すでに参加者なら何もしない。
// 権限の判定を先に行い、権限の無い人には相手の所属を漏らさない。
func (p Project) AddParticipant(ps access.ProjectScope, x Participant, exists bool) (Project, error) {
	if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	if !exists {
		if x.Kind.IsAgent() {
			return Project{}, fmt.Errorf("%w: unknown agent", domain.ErrValidation)
		}
		return Project{}, fmt.Errorf("%w: unknown participant", domain.ErrValidation)
	}
	if p.hasParticipant(x) {
		return p, nil
	}
	p.Participants = append(slices.Clone(p.Participants), x)
	return p, nil
}

// RemoveParticipant は x を参加者から外したコピーを返す。本人の脱退なら PermProjectManage は要らず、
// それ以外は要る。参加者でなければ ErrNotFound、オーナーを外す操作は ErrConflict(先にオーナーを移す)。
func (p Project) RemoveParticipant(ps access.ProjectScope, x Participant) (Project, error) {
	self := x.Kind.IsUser() && user.ID(x.ID).Principal() == ps.Workspace().Principal()
	if self {
		if err := p.requireSameProject(ps); err != nil {
			return Project{}, err
		}
	} else if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	i := p.indexOf(x)
	if i < 0 {
		return Project{}, fmt.Errorf("%w: participant", domain.ErrNotFound)
	}
	if x.Kind.IsUser() && user.ID(x.ID) == p.Owner {
		return Project{}, fmt.Errorf("%w: cannot remove the project owner", domain.ErrConflict)
	}
	p.Participants = slices.Delete(slices.Clone(p.Participants), i, i+1)
	return p, nil
}

// EditContext はコンテキストを差し替えたコピーを返す。エージェントの振る舞いを決める方針文書なので
// PermProjectManage が要る。
func (p Project) EditContext(ps access.ProjectScope, c Context) (Project, error) {
	if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	p.Context = c
	return p, nil
}

// VisibleTo は who がこのプロジェクトを見られるかを返す。公開なら誰でも、非公開なら人の参加者か
// 参加チームのメンバー(myTeams はその人が属するチーム)、エージェントの参加者だけ。エージェントはチームに
// 入らないので、エージェントは直接の参加者のときだけ見える。
func (p Project) VisibleTo(who principal.Principal, myTeams []team.ID) bool {
	if p.Visibility.IsPublic() {
		return true
	}
	if who.Kind.IsAgent() {
		return p.hasParticipant(Participant{Kind: ParticipantAgent, ID: who.ID})
	}
	return who.Kind.IsUser() && (p.hasUser(user.ID(who.ID)) || p.hasAnyTeam(myTeams))
}

// HasTeamAccess はチーム id がこのプロジェクトを見られるか(公開か、参加チームか)を返す。
func (p Project) HasTeamAccess(id team.ID) bool {
	return p.Visibility.IsPublic() || p.hasAnyTeam([]team.ID{id})
}

// requireManage はスコープがこのプロジェクトのものかと、実効ロールが PermProjectManage を持つかを確かめる。
func (p Project) requireManage(ps access.ProjectScope) error {
	if err := p.requireSameProject(ps); err != nil {
		return err
	}
	return ps.Require(access.PermProjectManage)
}

// requireSameProject は別のプロジェクト・ワークスペースのスコープを、存在を漏らさないよう ErrNotFound で拒む。
func (p Project) requireSameProject(ps access.ProjectScope) error {
	if ps.ProjectID() != uuid.UUID(p.ID) || ps.Workspace().WorkspaceID() != uuid.UUID(p.WorkspaceID) {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return nil
}

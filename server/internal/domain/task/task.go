// Package task はプロジェクトの中のタスクのドメインモデル。タスクは 1 段だけの子タスクを持て、
// 変更の差分(Diff)を履歴(activity)の形で返す。
package task

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	maxTitleLength = 200
	maxBodyLength  = 100000
)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid task id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Title はタスクのタイトル。trim 後 1〜200 文字。
type Title struct {
	v string
}

func NewTitle(raw string) (Title, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxTitleLength {
		return Title{}, fmt.Errorf("%w: task title must be 1-%d characters", domain.ErrValidation, maxTitleLength)
	}
	return Title{v: v}, nil
}

func (t Title) String() string {
	return t.v
}

// Body はタスクの本文(Markdown)。0〜100000 文字。
type Body struct {
	v string
}

func NewBody(raw string) (Body, error) {
	if utf8.RuneCountInString(raw) > maxBodyLength {
		return Body{}, fmt.Errorf("%w: task body must be at most %d characters", domain.ErrValidation, maxBodyLength)
	}
	return Body{v: raw}, nil
}

func (b Body) String() string {
	return b.v
}

// Task はプロジェクトの中のタスク。親子は 1 段だけ(親を持つタスクは子を持たない)。
// マイルストーンと親は別の集約なので ID で指し、有無は Has* で表す。
type Task struct {
	ID           ID
	WorkspaceID  workspace.ID
	ProjectID    project.ID
	Number       Number
	Title        Title
	Body         Body
	StatusID     status.ID
	Period       calendar.Period
	Labels       []label.ID
	Assignees    []Assignee
	MilestoneID  project.MilestoneID
	HasMilestone bool
	ParentID     ID
	HasParent    bool
	Issue        IssueSource
	HasIssue     bool
	Properties   map[property.ID]property.Value
	CreatedBy    principal.Principal
	// HandedBack は自動化(サービスアカウント)が人に戻したタスクの印。以後、自動の run を立てない。人がエージェントを
	// メンションして再開しても外さない。
	HandedBack bool
}

// Summary は一覧用のタスク。一覧の読み取りは本文を読まないので、その結果の Body はゼロ値(1 件の形に詰めるときは、
// 共通の項目のために本文の入った Task から変換することもある)。Task と別の型にして、一覧で読んだものを更新や保存に
// 渡して本文を空に書き戻せないようにする(更新は Task を読み直す)。
type Summary Task

// Create はスコープのプロジェクトにタスクを作る。PermTaskWrite が要る。initial は最初のステータス。
// hasParent なら parent の子にし、parent はこのプロジェクトのタスク(違えば unknown task)で、親を持たない
// こと(parentHasParent か parent.HasParent が true なら ErrValidation)。子は親のマイルストーンを引き継ぐ。
func Create(ps access.ProjectScope, number Number, title Title, body Body, initial status.Status, parent Task, hasParent bool, parentHasParent bool) (Task, error) {
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return Task{}, err
	}
	t := Task{
		ID:          NewID(),
		WorkspaceID: workspace.ID(ps.Workspace().WorkspaceID()),
		ProjectID:   project.ID(ps.ProjectID()),
		Number:      number,
		Title:       title,
		Body:        body,
		Labels:      []label.ID{},
		Assignees:   []Assignee{},
		Properties:  map[property.ID]property.Value{},
		CreatedBy:   ps.Workspace().Principal(),
	}
	if err := t.checkStatus(initial); err != nil {
		return Task{}, err
	}
	t.StatusID = initial.ID
	if !hasParent {
		return t, nil
	}
	if err := t.checkParent(parent, parentHasParent || parent.HasParent); err != nil {
		return Task{}, err
	}
	t.ParentID, t.HasParent = parent.ID, true
	t.MilestoneID, t.HasMilestone = parent.MilestoneID, parent.HasMilestone
	return t, nil
}

// Clone はこのタスクを同じプロジェクトに複製した新しいタスクと、複製から元への cloned の関連を返す。PermTaskWrite が
// 要り、ps はこのタスクのプロジェクトのスコープ(違えば ErrNotFound)。複製は新しい ID・number・initial のステータスで、
// 作成者は ps の主体、期間と取り込み元の Issue は写さない。タイトル・本文・ラベル・担当者・マイルストーン・プロパティ・親は写す(スライスと
// map は元と共有しないコピー)。
func (t Task) Clone(ps access.ProjectScope, number Number, initial status.Status) (Task, Relation, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, Relation{}, err
	}
	if err := t.checkStatus(initial); err != nil {
		return Task{}, Relation{}, err
	}
	c := t
	c.ID = NewID()
	c.Number = number
	c.StatusID = initial.ID
	c.Period = calendar.Period{}
	c.Issue, c.HasIssue = IssueSource{}, false
	c.Labels = slices.Clone(t.Labels)
	c.Assignees = slices.Clone(t.Assignees)
	c.Properties = maps.Clone(t.Properties)
	c.CreatedBy = ps.Workspace().Principal()
	c.HandedBack = false
	r, err := newRelation(c, t, RelationCloned)
	if err != nil {
		return Task{}, Relation{}, err
	}
	return c, r, nil
}

// Retitle はタイトルを変えたコピーを返す。
func (t Task) Retitle(ps access.ProjectScope, title Title) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	t.Title = title
	return t, nil
}

// EditBody は本文を変えたコピーを返す。
func (t Task) EditBody(ps access.ProjectScope, body Body) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	t.Body = body
	return t, nil
}

// ChangeStatus はステータスを s に変えたコピーを返す。重複扱いのステータスへの変更は重複元の指定と
// 一緒に行うものなので、ここでは ErrValidation で拒む。
func (t Task) ChangeStatus(ps access.ProjectScope, s status.Status) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	if err := t.checkStatus(s); err != nil {
		return Task{}, err
	}
	if s.Duplicate {
		return Task{}, fmt.Errorf("%w: a duplicate status requires the original task", domain.ErrValidation)
	}
	t.StatusID = s.ID
	return t, nil
}

// HandBack は自動化が直せなかったタスクを人に戻したコピーを返す。連絡先 contact を担当者に足し(今の担当者は残す。
// ゼロ値なら担当者を変えない)、人に戻した印を付ける。contact がプロジェクトのタスクを書けることは呼び出し元が確かめる。
func (t Task) HandBack(ps access.ProjectScope, contact user.ID) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	if contact != (user.ID{}) {
		a := Assignee{Kind: AssigneeUser, ID: uuid.UUID(contact)}
		if !slices.Contains(t.Assignees, a) {
			t.Assignees = append(slices.Clone(t.Assignees), a)
		}
	}
	t.HandedBack = true
	return t, nil
}

// IsHandedBack は自動化が人に戻したタスクかを返す。
func (t Task) IsHandedBack() bool {
	return t.HandedBack
}

// Reschedule は開始日と期限を変えたコピーを返す。
func (t Task) Reschedule(ps access.ProjectScope, period calendar.Period) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	t.Period = period
	return t, nil
}

// SetLabels はラベルを ls に置き換えたコピーを返す。重複は 1 つにまとめる。別のワークスペースのラベルは unknown label。
func (t Task) SetLabels(ps access.ProjectScope, ls []label.Label) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	ids := make([]label.ID, 0, len(ls))
	for _, l := range ls {
		if l.WorkspaceID != t.WorkspaceID {
			return Task{}, fmt.Errorf("%w: unknown label", domain.ErrValidation)
		}
		if !slices.Contains(ids, l.ID) {
			ids = append(ids, l.ID)
		}
	}
	t.Labels = ids
	return t, nil
}

// SetAssignees は担当者を as に置き換えたコピーを返す。重複は 1 つにまとめる。p はこのタスクのプロジェクトで、
// teamsOf は人が属するチームを返す。exists が false の相手(人・エージェントはワークスペースのメンバーでない、人は
// サービスアカウント、チームはワークスペースのチームでない)と、p を見られない相手(非公開なら、人は参加者か参加チームのメンバー、
// チームは参加チームだけが見られる。エージェントは非公開のプロジェクトを見られない)は、区別せず unknown assignee。
// 確かめるのは新しく足す相手だけで、今の担当者は送り直せばそのまま残す(ワークスペースから外れた・プロジェクトを
// 見られなくなった担当者を残す方針のため。今の担当者を含めて送る更新を拒まない)。
func (t Task) SetAssignees(ps access.ProjectScope, as []Assignee, exists func(Assignee) bool, p project.Project, teamsOf func(user.ID) []team.ID) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	if p.ID != t.ProjectID {
		return Task{}, fmt.Errorf("project %s is not the project of task %s", p.ID, t.ID)
	}
	out := make([]Assignee, 0, len(as))
	for _, a := range as {
		if !slices.Contains(t.Assignees, a) && (!exists(a) || !canSee(p, a, teamsOf)) {
			return Task{}, fmt.Errorf("%w: unknown assignee", domain.ErrValidation)
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	t.Assignees = out
	return t, nil
}

// canSee は担当者 a がプロジェクト p を見られるかを返す。
func canSee(p project.Project, a Assignee, teamsOf func(user.ID) []team.ID) bool {
	switch {
	case a.Kind.IsUser():
		return p.CanSee(project.Participant{Kind: project.ParticipantUser, ID: a.ID}, teamsOf(user.ID(a.ID)))
	case a.Kind.IsTeam():
		return p.CanSee(project.Participant{Kind: project.ParticipantTeam, ID: a.ID}, nil)
	default:
		// エージェントは、公開のプロジェクトか、直接の参加者になっている非公開のプロジェクトを見られる。
		return p.CanSee(project.Participant{Kind: project.ParticipantAgent, ID: a.ID}, nil)
	}
}

// SetMilestone はマイルストーンを m にしたコピーを返す。has が false なら外す。別のプロジェクトのマイルストーンは unknown milestone。
func (t Task) SetMilestone(ps access.ProjectScope, m project.Milestone, has bool) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	if !has {
		t.MilestoneID, t.HasMilestone = project.MilestoneID{}, false
		return t, nil
	}
	if m.ProjectID != t.ProjectID {
		return Task{}, fmt.Errorf("%w: unknown milestone", domain.ErrValidation)
	}
	t.MilestoneID, t.HasMilestone = m.ID, true
	return t, nil
}

// SetParent は親を parent にしたコピーを返す。has が false なら外す(常に可)。自分自身・別のプロジェクトのタスク
// (unknown task)・親を持つタスクを親にすること、子を持つタスク(selfHasChildren)に親を付けることは ErrValidation。
func (t Task) SetParent(ps access.ProjectScope, parent Task, has bool, selfHasChildren bool) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	if !has {
		t.ParentID, t.HasParent = ID{}, false
		return t, nil
	}
	if parent.ID == t.ID {
		return Task{}, fmt.Errorf("%w: a task cannot be its own parent", domain.ErrValidation)
	}
	if err := t.checkParent(parent, parent.HasParent); err != nil {
		return Task{}, err
	}
	if selfHasChildren {
		return Task{}, fmt.Errorf("%w: a task with subtasks cannot have a parent", domain.ErrValidation)
	}
	t.ParentID, t.HasParent = parent.ID, true
	return t, nil
}

// SetProperty はプロパティ def の値を v にしたコピーを返す。has が false なら値を消す。def はこのプロジェクトで
// 使える(UsableIn)ことを呼び出し元が確かめたもので、別のワークスペースの定義・別のプロジェクトの専用の定義は
// unknown property。
func (t Task) SetProperty(ps access.ProjectScope, def property.Definition, v property.Value, has bool) (Task, error) {
	if err := t.requireWrite(ps); err != nil {
		return Task{}, err
	}
	if def.WorkspaceID != t.WorkspaceID || (def.ProjectOnly && def.ProjectID != t.ProjectID) {
		return Task{}, fmt.Errorf("%w: unknown property", domain.ErrValidation)
	}
	props := make(map[property.ID]property.Value, len(t.Properties)+1)
	maps.Copy(props, t.Properties)
	if has {
		props[def.ID] = v
	} else {
		delete(props, def.ID)
	}
	t.Properties = props
	return t, nil
}

// MoveTo はタスクを from のプロジェクトから to のプロジェクトへ移し、番号を number にしたコピーを返す。両方で
// PermTaskWrite が要る。子タスクは単独では移せない(ErrConflict。先に親から外す)。同じプロジェクトへの移動は
// ErrValidation。マイルストーンはプロジェクトごとのものなので外す。ステータス・ラベル・担当者・プロパティの値はそのまま。
func (t Task) MoveTo(from, to access.ProjectScope, number Number) (Task, error) {
	if err := t.requireMove(from, to); err != nil {
		return Task{}, err
	}
	if t.HasParent {
		return Task{}, fmt.Errorf("%w: a subtask cannot be moved alone", domain.ErrConflict)
	}
	return t.relocate(to, number), nil
}

// MoveWithParent は、MoveTo で to のプロジェクトへ移した親 parent に付いて、子タスクを移したコピーを返す。
// 番号を number にし、マイルストーンを外す。parent の子でない・parent がまだ to のプロジェクトに無いときは ErrValidation。
func (t Task) MoveWithParent(from, to access.ProjectScope, parent Task, number Number) (Task, error) {
	if err := t.requireMove(from, to); err != nil {
		return Task{}, err
	}
	if !t.HasParent || t.ParentID != parent.ID || uuid.UUID(parent.ProjectID) != to.ProjectID() {
		return Task{}, fmt.Errorf("%w: the task does not follow a moved parent", domain.ErrValidation)
	}
	return t.relocate(to, number), nil
}

// requireMove は from がこのタスクのスコープで書けること、to が同じワークスペースの別のプロジェクトで書けることを確かめる。
// 別のワークスペースの to は、存在を漏らさないよう ErrNotFound。
func (t Task) requireMove(from, to access.ProjectScope) error {
	if err := t.requireWrite(from); err != nil {
		return err
	}
	if to.Workspace().WorkspaceID() != uuid.UUID(t.WorkspaceID) {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	if err := to.Require(access.PermTaskWrite); err != nil {
		return err
	}
	if to.ProjectID() == uuid.UUID(t.ProjectID) {
		return fmt.Errorf("%w: the task is already in the project", domain.ErrValidation)
	}
	return nil
}

func (t Task) relocate(to access.ProjectScope, number Number) Task {
	t.ProjectID = project.ID(to.ProjectID())
	t.Number = number
	t.MilestoneID, t.HasMilestone = project.MilestoneID{}, false
	return t
}

// CanDelete は ps がこのタスクを削除できるかを確かめる。子を持つタスクは ErrConflict(先に子を外すか消す)。
func (t Task) CanDelete(ps access.ProjectScope, hasChildren bool) error {
	if err := t.requireWrite(ps); err != nil {
		return err
	}
	if hasChildren {
		return fmt.Errorf("%w: a task with subtasks cannot be deleted", domain.ErrConflict)
	}
	return nil
}

// checkStatus は別のワークスペースのステータスを unknown status で拒む。
func (t Task) checkStatus(s status.Status) error {
	if s.WorkspaceID != t.WorkspaceID {
		return fmt.Errorf("%w: unknown status", domain.ErrValidation)
	}
	return nil
}

// checkParent は parent がこのタスクの親になれるかを確かめる。別のプロジェクトのタスクは存在しない ID と
// 区別しないよう unknown task にし、それを先に判定する。parentHasParent なら 2 段を超えるので ErrValidation。
func (t Task) checkParent(parent Task, parentHasParent bool) error {
	if parent.ProjectID != t.ProjectID || parent.WorkspaceID != t.WorkspaceID {
		return fmt.Errorf("%w: unknown task", domain.ErrValidation)
	}
	if parentHasParent {
		return fmt.Errorf("%w: the parent must be a top-level task", domain.ErrValidation)
	}
	return nil
}

// requireWrite は別のプロジェクト・ワークスペースのスコープを、存在を漏らさないよう ErrNotFound で拒んでから
// PermTaskWrite を確かめる。
func (t Task) requireWrite(ps access.ProjectScope) error {
	if ps.ProjectID() != uuid.UUID(t.ProjectID) || ps.Workspace().WorkspaceID() != uuid.UUID(t.WorkspaceID) {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return ps.Require(access.PermTaskWrite)
}

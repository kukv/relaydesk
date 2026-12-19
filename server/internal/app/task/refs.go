package apptask

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// refs は本文で参照された行を読んだもの。指定されていない項目はゼロ値のまま。
type refs struct {
	status    status.Status
	labels    []label.Label
	milestone project.Milestone
	defs      map[property.ID]property.Definition
	// exists は担当者がいるか(人・エージェントはワークスペースのメンバー、チームはワークスペースのチーム)。
	exists map[task.Assignee]bool
	// teamsOf は担当者の人が入っているチーム。
	teamsOf map[user.ID][]team.ID
}

// loadRefs は本文で参照する行を、ロック順(チーム → ステータス → ラベル → プロパティ定義 → マイルストーン)に
// FOR SHARE で読み、担当者の人・エージェントの所属を調べる。ワークスペースの行を押さえた後、対象のタスクを
// 押さえる前に呼ぶ。無い・別のワークスペースのもの・見えないものは ErrValidation(unknown <種類>)。担当者だけは
// 集約が unknown assignee で判定するので、ここではいるかどうかを exists に詰めるだけにする。サービスアカウントは
// 担当者にできないので、メンバーでもいないものとする(人に戻す HandBack は連絡先を集約の HandBack で足し、ここを通らない)。
func (s *Service) loadRefs(ctx context.Context, ps access.ProjectScope, f Fields) (refs, error) {
	scope := ps.Workspace()
	r := refs{exists: map[task.Assignee]bool{}, teamsOf: map[user.ID][]team.ID{}}
	teamsExist := false
	if f.SetAssignees {
		var err error
		if teamsExist, err = s.teamsExist(ctx, scope, f.Assignees); err != nil {
			return refs{}, err
		}
	}
	var err error
	if f.SetStatus {
		if r.status, err = s.statuses.FindShared(ctx, scope, f.Status); err != nil {
			return refs{}, err
		}
	}
	if f.SetLabels {
		if r.labels, err = s.labels.FindSharedMany(ctx, scope, f.Labels); err != nil {
			return refs{}, err
		}
	}
	if len(f.Properties) > 0 {
		defs, err := s.properties.FindSharedMany(ctx, ps, f.propertyIDs())
		if err != nil {
			return refs{}, err
		}
		r.defs = make(map[property.ID]property.Definition, len(defs))
		for _, d := range defs {
			r.defs[d.ID] = d
		}
	}
	if f.SetMilestone && f.HasMilestone {
		if r.milestone, err = s.projectRows.FindMilestoneShared(ctx, ps, f.Milestone); err != nil {
			return refs{}, err
		}
	}
	if !f.SetAssignees {
		return r, nil
	}
	ws := workspace.ID(scope.WorkspaceID())
	var members workspace.Workspace
	if slices.ContainsFunc(f.Assignees, func(a task.Assignee) bool { return a.Kind.IsUser() }) {
		if members, err = s.members.Find(ctx, scope); err != nil {
			return refs{}, err
		}
	}
	for _, a := range f.Assignees {
		switch {
		case a.Kind.IsTeam():
			r.exists[a] = teamsExist
		case a.Kind.IsUser():
			m, ok := members.MemberOf(user.ID(a.ID).Principal())
			r.exists[a] = ok && !m.IsServiceAccount()
			ts, err := s.teams.ListByMember(ctx, scope, user.ID(a.ID))
			if err != nil {
				return refs{}, err
			}
			ids := make([]team.ID, 0, len(ts))
			for _, t := range ts {
				ids = append(ids, t.ID)
			}
			r.teamsOf[user.ID(a.ID)] = ids
		case a.Kind.IsAgent():
			ok, err := s.isMember(ctx, ws, principal.Principal{Kind: principal.KindAgent, ID: a.ID})
			if err != nil {
				return refs{}, err
			}
			r.exists[a] = ok
		}
	}
	return r, nil
}

// lockCloneRefs は複製する元のタスク t が参照する行と、複製の最初のステータス initial を、ロック順(チーム →
// ステータス → ラベル → プロパティ定義 → マイルストーン)に FOR SHARE で押さえる。プロパティの定義は、選択を外した
// ものも写すので、使えるかを問わずに押さえる(loadRefs のプロパティの部分は使わない)。
func (s *Service) lockCloneRefs(ctx context.Context, ps access.ProjectScope, t task.Task, initial status.ID) (refs, error) {
	r, err := s.loadRefs(ctx, ps, Fields{
		Status: initial, SetStatus: true,
		Labels: t.Labels, SetLabels: true,
		Assignees: t.Assignees, SetAssignees: true,
	})
	if err != nil {
		return refs{}, err
	}
	ids := make([]property.ID, 0, len(t.Properties))
	for id := range t.Properties {
		ids = append(ids, id)
	}
	if _, err := s.properties.FindSharedManyForClone(ctx, ps, ids); err != nil {
		return refs{}, err
	}
	if t.HasMilestone {
		if r.milestone, err = s.projectRows.FindMilestoneShared(ctx, ps, t.MilestoneID); err != nil {
			return refs{}, err
		}
	}
	return r, nil
}

// sameCloneRefs は a と b の、複製のために押さえる参照(ラベル・担当者・マイルストーン・プロパティの定義 ID・親)が
// 同じかを返す。ラベルと担当者は並びを問わない。
func sameCloneRefs(a, b task.Task) bool {
	if a.HasMilestone != b.HasMilestone || (a.HasMilestone && a.MilestoneID != b.MilestoneID) {
		return false
	}
	if a.HasParent != b.HasParent || (a.HasParent && a.ParentID != b.ParentID) {
		return false
	}
	if len(a.Properties) != len(b.Properties) {
		return false
	}
	for id := range a.Properties {
		if _, ok := b.Properties[id]; !ok {
			return false
		}
	}
	return sameSet(a.Labels, b.Labels) && sameSet(a.Assignees, b.Assignees)
}

// sameSet は a と b が同じ要素の集合かを返す(並びと重複を問わない)。
func sameSet[T comparable](a, b []T) bool {
	in := func(xs []T) map[T]bool {
		m := make(map[T]bool, len(xs))
		for _, x := range xs {
			m[x] = true
		}
		return m
	}
	ma, mb := in(a), in(b)
	if len(ma) != len(mb) {
		return false
	}
	for x := range ma {
		if !mb[x] {
			return false
		}
	}
	return true
}

// teamsExist は担当者のチームをすべて FOR SHARE で押さえ、すべてワークスペースのチームかを返す。1 つでも無ければ
// false(どれが無いかは集約の unknown assignee で区別しない)。
func (s *Service) teamsExist(ctx context.Context, scope access.WorkspaceScope, as []task.Assignee) (bool, error) {
	ids := []team.ID{}
	for _, a := range as {
		if a.Kind.IsTeam() {
			ids = append(ids, team.ID(a.ID))
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	_, err := s.teams.FindSharedMany(ctx, scope, ids)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, domain.ErrValidation):
		return false, nil
	default:
		return false, err
	}
}

// isMember は p がワークスペースのメンバーかを返す。ErrNotFound だけを false にし、他のエラーは返す。
func (s *Service) isMember(ctx context.Context, ws workspace.ID, p principal.Principal) (bool, error) {
	_, err := s.members.FindMembership(ctx, ws, p)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, domain.ErrNotFound):
		return false, nil
	default:
		return false, err
	}
}

// applyPatch は patch の項目を集約のメソッドで、Patch の順(タイトル → 本文 → ステータス → 期間 → ラベル → 担当者 →
// マイルストーン → 親 → プロパティ)に t に適用したコピーを返す。parent と selfHasChildren は親を付けるときだけ使う。
// 重複元(original)を指定したときは、ステータスを MarkDuplicate で変え、作る関連も返す。
func (s *Service) applyPatch(ctx context.Context, ps access.ProjectScope, t task.Task, patch Patch, r refs, p project.Project,
	parent task.Task, selfHasChildren bool, original task.Task,
) (task.Task, task.Relation, error) {
	var err error
	if patch.SetTitle {
		if t, err = t.Retitle(ps, patch.Title); err != nil {
			return task.Task{}, task.Relation{}, err
		}
	}
	if patch.SetBody {
		if t, err = t.EditBody(ps, patch.Body); err != nil {
			return task.Task{}, task.Relation{}, err
		}
	}
	f := patch.Fields
	var rel task.Relation
	if patch.HasDuplicateOf {
		if t, rel, err = t.MarkDuplicate(ps, r.status, original); err != nil {
			return task.Task{}, task.Relation{}, err
		}
		f.SetStatus = false // ステータスは MarkDuplicate で変えた。
	}
	if t, err = s.applyFields(ps, t, f, r, p); err != nil {
		return task.Task{}, task.Relation{}, err
	}
	if patch.SetParent {
		if t, err = t.SetParent(ps, parent, patch.HasParent, selfHasChildren); err != nil {
			return task.Task{}, task.Relation{}, err
		}
	}
	if t, err = s.applyProperties(ctx, ps, t, f, r); err != nil {
		return task.Task{}, task.Relation{}, err
	}
	return t, rel, nil
}

// applyFields は作成と更新で共通の項目のうち、プロパティの値より前のもの(ステータス・期間・ラベル・担当者・
// マイルストーン)を t に適用したコピーを返す。r は loadRefs で読んだもの、p は t のプロジェクト。
func (s *Service) applyFields(ps access.ProjectScope, t task.Task, f Fields, r refs, p project.Project) (task.Task, error) {
	var err error
	if f.SetStatus {
		if t, err = t.ChangeStatus(ps, r.status); err != nil {
			return task.Task{}, err
		}
	}
	period, changed, err := f.period(t.Period)
	if err != nil {
		return task.Task{}, err
	}
	if changed {
		if t, err = t.Reschedule(ps, period); err != nil {
			return task.Task{}, err
		}
	}
	if f.SetLabels {
		if t, err = t.SetLabels(ps, r.labels); err != nil {
			return task.Task{}, err
		}
	}
	if f.SetAssignees {
		exists := func(a task.Assignee) bool { return r.exists[a] }
		teamsOf := func(uid user.ID) []team.ID { return r.teamsOf[uid] }
		if t, err = t.SetAssignees(ps, f.Assignees, exists, p, teamsOf); err != nil {
			return task.Task{}, err
		}
	}
	if f.SetMilestone {
		if t, err = t.SetMilestone(ps, r.milestone, f.HasMilestone); err != nil {
			return task.Task{}, err
		}
	}
	return t, nil
}

// applyProperties はプロパティの値を定義 ID の昇順に適用する。今の値(アーカイブ済みの選択肢を含む)は ParseValue の
// current に渡して保てるようにする。
func (s *Service) applyProperties(ctx context.Context, ps access.ProjectScope, t task.Task, f Fields, r refs) (task.Task, error) {
	ids := f.propertyIDs()
	slices.SortFunc(ids, func(a, b property.ID) int { return strings.Compare(a.String(), b.String()) })
	ws := workspace.ID(ps.Workspace().WorkspaceID())
	// ParseValue の isMember はエラーを返せないので、所属を調べたときのエラーを拾っておき、400 にせずに返す。
	var lookupErr error
	isMember := func(uid user.ID) bool {
		ok, err := s.isMember(ctx, ws, uid.Principal())
		if err != nil && lookupErr == nil {
			lookupErr = err
		}
		return ok
	}
	for _, id := range ids {
		in, def := f.Properties[id], r.defs[id]
		if in.Clear {
			var err error
			if t, err = t.SetProperty(ps, def, property.Value{}, false); err != nil {
				return task.Task{}, err
			}
			continue
		}
		current, hasCurrent := t.Properties[id]
		v, err := def.ParseValue(in.Raw, isMember, current, hasCurrent)
		if lookupErr != nil {
			return task.Task{}, lookupErr
		}
		if err != nil {
			return task.Task{}, err
		}
		if t, err = t.SetProperty(ps, def, v, true); err != nil {
			return task.Task{}, err
		}
	}
	return t, nil
}

package apptask

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// VisibleProperty はタスクの表示に出すプロパティの値と、その定義。
type VisibleProperty struct {
	Definition property.Definition
	Value      property.Value
}

// TaskView は表示用のタスク。Properties には、そのプロジェクトで使える(UsableIn)定義の値だけを、プロジェクトから
// 見た定義の並び順に入れる。使っていない定義の値は保存したまま出さない(選択し直せば元の値が出る)。PullRequests は
// 紐づいたプルリクエストの状態ごとの数。
type TaskView struct {
	Task         task.Task
	Key          task.Key
	Properties   []VisibleProperty
	PullRequests github.PullRequestCounts
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// SummaryView は一覧の表示用のタスク。本文を持たないほかは TaskView と同じ。
type SummaryView struct {
	Task         task.Summary
	Key          task.Key
	Properties   []VisibleProperty
	PullRequests github.PullRequestCounts
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// bodyless は一覧で読んだタスクを、表示用に組み立てる間だけ TaskRecord にする(本文は空のまま)。
func bodyless(recs []SummaryRecord) []TaskRecord {
	out := make([]TaskRecord, 0, len(recs))
	for _, r := range recs {
		out = append(out, TaskRecord{Task: task.Task(r.Task), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	}
	return out
}

func summaryViews(vs []TaskView) []SummaryView {
	out := make([]SummaryView, 0, len(vs))
	for _, v := range vs {
		out = append(out, SummaryView{
			Task: task.Summary(v.Task), Key: v.Key, Properties: v.Properties, PullRequests: v.PullRequests,
			CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
		})
	}
	return out
}

// reload はタスクを作成・更新日時つきで読み直して表示用にする。
func (s *Service) reload(ctx context.Context, ps access.ProjectScope, p project.Project, id task.ID) (TaskView, error) {
	rec, err := s.repo.Find(ctx, ps, id)
	if err != nil {
		return TaskView{}, err
	}
	vs, err := s.views(ctx, ps, p, []TaskRecord{rec})
	if err != nil {
		return TaskView{}, err
	}
	return vs[0], nil
}

// views はプロジェクト p のタスクを表示用にする。紐づいたプルリクエストの数は 1 回の問い合わせでまとめて数える。
func (s *Service) views(ctx context.Context, ps access.ProjectScope, p project.Project, recs []TaskRecord) ([]TaskView, error) {
	pps, err := s.properties.ListForProject(ctx, ps)
	if err != nil {
		return nil, err
	}
	ids := make([]task.ID, 0, len(recs))
	for _, rec := range recs {
		ids = append(ids, rec.Task.ID)
	}
	counts, err := s.pullRequests.CountsForTasks(ctx, ps, ids)
	if err != nil {
		return nil, err
	}
	usable := make([]property.Definition, 0, len(pps))
	for _, pp := range pps {
		if pp.Definition.UsableIn(p.ID, pp.Selected) {
			usable = append(usable, pp.Definition)
		}
	}
	out := make([]TaskView, 0, len(recs))
	for _, rec := range recs {
		props := make([]VisibleProperty, 0, len(usable))
		for _, d := range usable {
			if v, ok := rec.Task.Properties[d.ID]; ok {
				props = append(props, VisibleProperty{Definition: d, Value: v})
			}
		}
		out = append(out, TaskView{
			Task:         rec.Task,
			Key:          task.NewKey(p.Key, rec.Task.Number),
			Properties:   props,
			PullRequests: counts[rec.Task.ID],
			CreatedAt:    rec.CreatedAt,
			UpdatedAt:    rec.UpdatedAt,
		})
	}
	return out, nil
}

// children はスコープのプロジェクトの、id を親に持つタスクを ID 昇順に返す。行は押さえない。
func (s *Service) children(ctx context.Context, ps access.ProjectScope, id task.ID) ([]task.Task, error) {
	ids, err := s.repo.ListChildIDs(ctx, ps, id)
	if err != nil {
		return nil, err
	}
	out := make([]task.Task, 0, len(ids))
	for _, cid := range ids {
		rec, err := s.repo.Find(ctx, ps, cid)
		if err != nil {
			return nil, err
		}
		out = append(out, rec.Task)
	}
	return out, nil
}

package apptask

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/access"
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
// 見た定義の並び順に入れる。使っていない定義の値は保存したまま出さない(選択し直せば元の値が出る)。
type TaskView struct {
	Task       task.Task
	Key        task.Key
	Properties []VisibleProperty
	CreatedAt  time.Time
	UpdatedAt  time.Time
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

// views はプロジェクト p のタスクを表示用にする。
func (s *Service) views(ctx context.Context, ps access.ProjectScope, p project.Project, recs []TaskRecord) ([]TaskView, error) {
	pps, err := s.properties.ListForProject(ctx, ps)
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
			Task:       rec.Task,
			Key:        task.NewKey(p.Key, rec.Task.Number),
			Properties: props,
			CreatedAt:  rec.CreatedAt,
			UpdatedAt:  rec.UpdatedAt,
		})
	}
	return out, nil
}

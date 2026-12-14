package apptest

import (
	"context"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// PullRequests は app.PullRequestCounter(と apptask.PullRequestCounts)のフェイク。どのタスクにも Counts を返す
// (ゼロ値なら紐づいた PR なし)。TaskPullRequests はどのタスクにも空の一覧を返す。
type PullRequests struct {
	Counts github.PullRequestCounts
}

func (p *PullRequests) CountForTask(context.Context, access.ProjectScope, task.ID) (github.PullRequestCounts, error) {
	return p.Counts, nil
}

func (p *PullRequests) CountsForTasks(_ context.Context, _ access.ProjectScope, ids []task.ID) (map[task.ID]github.PullRequestCounts, error) {
	out := make(map[task.ID]github.PullRequestCounts, len(ids))
	for _, id := range ids {
		out[id] = p.Counts
	}
	return out, nil
}

func (p *PullRequests) TaskPullRequests(context.Context, access.ProjectScope, task.ID) ([]appgithub.PullRequestView, error) {
	return []appgithub.PullRequestView{}, nil
}

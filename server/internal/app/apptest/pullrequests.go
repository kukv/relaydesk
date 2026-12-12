package apptest

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// PullRequests は app.PullRequestCounter のフェイク。どのタスクにも Counts を返す(ゼロ値なら紐づいた PR なし)。
type PullRequests struct {
	Counts github.PullRequestCounts
}

func (p *PullRequests) CountForTask(context.Context, access.ProjectScope, task.ID) (github.PullRequestCounts, error) {
	return p.Counts, nil
}

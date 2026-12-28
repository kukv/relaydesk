package mcpapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/listbudget"
	"github.com/kukv/relaydesk/server/internal/http/reqcancel"
)

// 道具の入力。ID は UUID の文字列で受けて道具の中で読む(形式不正をプロトコルのエラーでなく道具のエラーにするため)。

type workspaceIn struct {
	WorkspaceID string `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
}

type taskKeyIn struct {
	WorkspaceID string `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	Key         string `json:"key" jsonschema:"タスクのキー(例: ABC-123)"`
}

type projectIn struct {
	WorkspaceID string `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	ProjectID   string `json:"projectId" jsonschema:"プロジェクトの ID(UUID)。list_projects で得た id を使う(キーではない)"`
}

type searchIn struct {
	WorkspaceID string `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	Query       string `json:"query" jsonschema:"検索するキーワード"`
}

type assigneeIn struct {
	Kind string `json:"kind" jsonschema:"user・agent・team のいずれか。user と agent は get_workspace_catalog の members の kind と id を使う。team の ID を得る道具は無いので、team は既存のタスクの assignees にあるものを残すときだけ指定する"`
	ID   string `json:"id" jsonschema:"担当者の ID(UUID)。user と agent は get_workspace_catalog の members の id。team は既存のタスクの assignees の id"`
}

type listTasksIn struct {
	WorkspaceID string             `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	StatusIDs   []string           `json:"statusIds,omitempty" jsonschema:"ステータスの ID の一覧(get_workspace_catalog の statuses の id)。どれかのステータスのタスクに絞る"`
	Assignees   []filterAssigneeIn `json:"assignees,omitempty" jsonschema:"担当者の一覧。どれかが担当のタスクに絞る"`
	LabelIDs    []string           `json:"labelIds,omitempty" jsonschema:"ラベルの ID の一覧(get_workspace_catalog の labels の id)。どれかのラベルが付いたタスクに絞る"`
	DueFrom     string             `json:"dueFrom,omitempty" jsonschema:"期限がこの日以降(YYYY-MM-DD。この日を含む)のタスクに絞る"`
	DueTo       string             `json:"dueTo,omitempty" jsonschema:"期限がこの日以前(YYYY-MM-DD。この日を含む)のタスクに絞る"`
	NoDue       bool               `json:"noDue,omitempty" jsonschema:"true なら期限の無いタスクだけに絞る。dueFrom・dueTo とは一緒に指定できない"`
	Cursor      string             `json:"cursor,omitempty" jsonschema:"続きを読むときに、前の結果の nextCursor をそのまま渡す。ほかの条件は前と同じにする。省略すると先頭から"`
}

type myTasksIn struct {
	WorkspaceID string `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"続きを読むときに、前の結果の nextCursor をそのまま渡す。省略すると先頭から"`
}

type filterAssigneeIn struct {
	Kind string `json:"kind" jsonschema:"user・agent・team のいずれか。user と agent は get_workspace_catalog の members の kind と id を使う。team の ID は既存のタスクの assignees にあるものを使う"`
	ID   string `json:"id" jsonschema:"担当者の ID(UUID)"`
}

// listTasksOut は list_tasks・list_my_tasks の結果の 1 ページ。続きがあれば truncated を立てて nextCursor を入れる。
type listTasksOut struct {
	Tasks      []taskSummaryOut `json:"tasks"`
	Truncated  bool             `json:"truncated" jsonschema:"true なら続きがある。nextCursor を cursor に渡して読む"`
	NextCursor string           `json:"nextCursor,omitempty" jsonschema:"続きを読むカーソル。続きが無ければ項目ごと無い"`
}

// taskListBudget は list_tasks・list_my_tasks の 1 回の結果に入れる tasks のバイト数の上限。結果は structuredContent と
// text の両方に載るので、REST より小さくする。
const taskListBudget = 256 << 10

func toPageRequest(cursor string) (apptask.PageRequest, error) {
	if cursor == "" {
		return apptask.PageRequest{}, nil
	}
	after, err := task.ParseCursor(cursor)
	if err != nil {
		return apptask.PageRequest{}, err
	}
	return apptask.PageRequest{After: after}, nil
}

// toTaskList はページを結果にする。taskListBudget を超える分は次のページに回す。
func toTaskList(page apptask.SummaryPage) (listTasksOut, error) {
	tasks := toTasks(page.Items)
	n, err := listbudget.Fit(tasks, taskListBudget)
	if err != nil {
		return listTasksOut{}, err
	}
	_, next := page.Head(n)
	return listTasksOut{Tasks: tasks[:n], Truncated: !next.IsZero(), NextCursor: next.String()}, nil
}

type createTaskIn struct {
	WorkspaceID string       `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	ProjectID   string       `json:"projectId" jsonschema:"作成先のプロジェクトの ID(UUID)。list_projects で得た id を使う(キーではない)"`
	Title       string       `json:"title" jsonschema:"タイトル(必須)"`
	Body        string       `json:"body,omitempty" jsonschema:"本文(Markdown)。省略すると空"`
	StatusID    *string      `json:"statusId,omitempty" jsonschema:"ステータスの ID。get_workspace_catalog の statuses の id。省略すると未着手の既定のステータス"`
	Assignees   []assigneeIn `json:"assignees,omitempty" jsonschema:"担当者。省略すると担当者なし"`
	DueDate     *string      `json:"dueDate,omitempty" jsonschema:"期限(YYYY-MM-DD)。省略すると期限なし"`
	LabelIDs    []string     `json:"labelIds,omitempty" jsonschema:"ラベルの ID の一覧。get_workspace_catalog の labels の id"`
	MilestoneID *string      `json:"milestoneId,omitempty" jsonschema:"マイルストーンの ID。作成先のプロジェクトの list_milestones で得た id を使う。省略するとマイルストーンなし"`
}

type updateTaskIn struct {
	WorkspaceID string       `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	Key         string       `json:"key" jsonschema:"更新するタスクのキー(例: ABC-123)"`
	Title       *string      `json:"title,omitempty" jsonschema:"新しいタイトル。省略すると変えない"`
	Body        *string      `json:"body,omitempty" jsonschema:"新しい本文(Markdown)。全体を置き換える。省略すると変えない"`
	StatusID    *string      `json:"statusId,omitempty" jsonschema:"新しいステータスの ID。get_workspace_catalog の statuses の id。省略すると変えない"`
	Assignees   []assigneeIn `json:"assignees,omitempty" jsonschema:"新しい担当者の一覧。指定すると担当者を丸ごと置き換える(今の担当者を残すなら含める)。空の配列で全員外す。省略すると変えない"`
	DueDate     *string      `json:"dueDate,omitempty" jsonschema:"新しい期限(YYYY-MM-DD)。空文字で期限を外す。省略すると変えない"`
	LabelIDs    []string     `json:"labelIds,omitempty" jsonschema:"新しいラベルの ID の一覧。指定するとラベルを丸ごと置き換える。空の配列で全部外す。省略すると変えない"`
	MilestoneID *string      `json:"milestoneId,omitempty" jsonschema:"新しいマイルストーンの ID。タスクのプロジェクトの list_milestones で得た id を使う。空文字でマイルストーンから外す。省略すると変えない"`
	ParentKey   *string      `json:"parentKey,omitempty" jsonschema:"親にするタスクのキー(例: ABC-123)。このタスクをその子タスクにする。空文字で親から外す。省略すると変えない"`
}

type addCommentIn struct {
	WorkspaceID string `json:"workspaceId" jsonschema:"ワークスペースの ID(UUID)。list_workspaces で得た id を使う"`
	Key         string `json:"key" jsonschema:"コメントするタスクのキー(例: ABC-123)"`
	Body        string `json:"body" jsonschema:"コメントの本文(Markdown)"`
}

type noInput struct{}

func registerTools(s *mcp.Server, d Deps) {
	addTool(s, &mcp.Tool{
		Name:        "list_workspaces",
		Description: "自分が参加しているワークスペースの一覧を返す。ほかの道具の workspaceId には、ここで得た id を使う。",
	}, func(ctx context.Context, actor user.ID, _ noInput) (workspacesOut, error) {
		list, err := d.Workspaces.ListMine(ctx, actor)
		if err != nil {
			return workspacesOut{}, err
		}
		out := workspacesOut{Workspaces: make([]workspaceOut, 0, len(list))}
		for _, ws := range list {
			out.Workspaces = append(out.Workspaces, toWorkspace(ws))
		}
		return out, nil
	})

	addTool(s, &mcp.Tool{
		Name:        "list_projects",
		Description: "ワークスペースの中で自分が見られるプロジェクトの一覧を返す。create_task の projectId には、ここで得た id(キーではない)を使う。",
	}, func(ctx context.Context, actor user.ID, in workspaceIn) (projectsOut, error) {
		ws, err := parseWorkspace(in.WorkspaceID)
		if err != nil {
			return projectsOut{}, err
		}
		list, err := d.Projects.List(ctx, actor, ws)
		if err != nil {
			return projectsOut{}, err
		}
		out := projectsOut{Projects: make([]projectOut, 0, len(list))}
		for _, v := range list {
			out.Projects = append(out.Projects, toProject(v))
		}
		return out, nil
	})

	addTool(s, &mcp.Tool{
		Name: "list_milestones",
		Description: "プロジェクトのマイルストーンの一覧(ID と名前)を期限の昇順で返す。projectId は list_projects で得た id。" +
			"create_task・update_task の milestoneId には、ここで得た id を使う。見られないプロジェクトは not found になる。",
	}, func(ctx context.Context, actor user.ID, in projectIn) (milestonesOut, error) {
		ws, err := parseWorkspace(in.WorkspaceID)
		if err != nil {
			return milestonesOut{}, err
		}
		pid, err := parseID(in.ProjectID, "projectId")
		if err != nil {
			return milestonesOut{}, err
		}
		list, err := d.Projects.ListMilestones(ctx, actor, ws, project.ID(pid))
		if err != nil {
			return milestonesOut{}, err
		}
		return toMilestones(list), nil
	})

	addTool(s, &mcp.Tool{
		Name: "list_my_tasks",
		Description: "ワークスペースの中で自分(か自分のチーム)が担当しているタスク(見られるプロジェクトのもの)の一覧を返す。" +
			"完了・中止のタスクも含むので、終わっていないものだけを見るときは get_workspace_catalog の statuses の category で絞る。" +
			"本文・コメント・関連は含まないので、詳細は get_task で読む。" +
			"1 回で返すのは一部のことがある(truncated が true なら、nextCursor を cursor に渡して続きを読む)。",
	}, func(ctx context.Context, actor user.ID, in myTasksIn) (listTasksOut, error) {
		ws, err := parseWorkspace(in.WorkspaceID)
		if err != nil {
			return listTasksOut{}, err
		}
		page, err := toPageRequest(in.Cursor)
		if err != nil {
			return listTasksOut{}, err
		}
		res, err := d.Tasks.MyTasks(ctx, actor, ws, page)
		if err != nil {
			return listTasksOut{}, err
		}
		return toTaskList(res)
	})

	addTool(s, &mcp.Tool{
		Name: "search_tasks",
		Description: "ワークスペースのタスク(タイトル・本文)とコメントをキーワードの部分一致で検索する。見られるプロジェクトのものだけを返す。" +
			"query は全体を 1 つの語句として探すので、短い語にする。関連するタスクを探すときは、言い換えて何度か呼ぶ(別の言い方・英語・略語など)。" +
			"当たったタスクは key を get_task に渡して詳細を読む。",
	}, func(ctx context.Context, actor user.ID, in searchIn) (searchOut, error) {
		ws, err := parseWorkspace(in.WorkspaceID)
		if err != nil {
			return searchOut{}, err
		}
		q, err := search.NewQuery(in.Query)
		if err != nil {
			return searchOut{}, err
		}
		res, err := d.Search.Search(ctx, actor, ws, q)
		if err != nil {
			return searchOut{}, err
		}
		return toSearch(res), nil
	})

	addTool(s, &mcp.Tool{
		Name: "list_tasks",
		Description: "ワークスペースのタスク(見られるプロジェクトのもの。子タスクを含む)を、ステータス・担当者・ラベル・期限で絞って返す。" +
			"項目の中はどれかに当たれば合い、指定した項目はすべて合うものだけを返す。何も指定しなければ全部を返す。" +
			"statusIds・labelIds・assignees は get_workspace_catalog で得た id を使う(名前ではない)。期限切れは dueTo に昨日の日付を渡して探す。" +
			"1 回で返すのは 100 件まで(大きいタスクがあるとそれより少ない)。truncated が true なら、同じ条件で nextCursor を cursor に渡して続きを読むか、条件を足して絞り直す。" +
			"1 回に調べるタスクの数にも限りがあるので、tasks が 0 件でも truncated が true のことがある。続きを読めばその先に合うものがありうる(truncated が false になるまで読む)。" +
			"キーワードで探すときは search_tasks を使う。本文は含まないので get_task で読む。",
	}, func(ctx context.Context, actor user.ID, in listTasksIn) (listTasksOut, error) {
		ws, err := parseWorkspace(in.WorkspaceID)
		if err != nil {
			return listTasksOut{}, err
		}
		f, err := toFilter(in)
		if err != nil {
			return listTasksOut{}, err
		}
		page, err := toPageRequest(in.Cursor)
		if err != nil {
			return listTasksOut{}, err
		}
		res, err := d.Tasks.Find(ctx, actor, ws, f, page)
		if err != nil {
			return listTasksOut{}, err
		}
		return toTaskList(res)
	})

	addTool(s, &mcp.Tool{
		Name: "get_task",
		Description: "タスクをキー(例: ABC-123)で読み、本文・コメント・関連・紐づいたプルリクエストを返す。" +
			"コメントは新しいものから 100 件まで(大きいとそれより少ない)を古い順に返す。commentsTruncated が true なら、それより古いコメントが omittedComments 件あり、この道具では読めない。" +
			"関連(relations)の相手と親(parent)はキーも返すので、get_task で続けて読める(関連の相手が 50 件を超えると、51 件目の相手からは taskId だけ)。" +
			"ステータス・ラベル・担当者は ID で返るので、名前は get_workspace_catalog で引く(マイルストーンの名前は list_milestones)。見られないタスクは not found になる。",
	}, func(ctx context.Context, actor user.ID, in taskKeyIn) (taskDetailOut, error) {
		return getTask(ctx, d, actor, in)
	})

	addTool(s, &mcp.Tool{
		Name: "get_workspace_catalog",
		Description: "ワークスペースのステータス・ラベルと、担当者にできるメンバー(人とエージェント。閲覧者と自動化のアカウントは含まない)の一覧を返す。" +
			"create_task・update_task の statusId・labelIds・assignees には、ここで得た id を使う。",
	}, func(ctx context.Context, actor user.ID, in workspaceIn) (catalogOut, error) {
		ws, err := parseWorkspace(in.WorkspaceID)
		if err != nil {
			return catalogOut{}, err
		}
		sts, err := d.Statuses.List(ctx, actor, ws)
		if err != nil {
			return catalogOut{}, err
		}
		ls, err := d.Labels.List(ctx, actor, ws)
		if err != nil {
			return catalogOut{}, err
		}
		w, err := d.Workspaces.Get(ctx, actor, ws)
		if err != nil {
			return catalogOut{}, err
		}
		return toCatalog(sts, ls, w), nil
	})

	addTool(s, &mcp.Tool{
		Name: "create_task",
		Description: "プロジェクトにタスクを作り、作ったタスクを返す(キーは結果の key)。projectId は list_projects で得た id。" +
			"statusId・labelIds・assignees を指定するときは、先に get_workspace_catalog で候補を取る(名前ではなく id を渡す)。" +
			"milestoneId は list_milestones で得た id。",
	}, func(ctx context.Context, actor user.ID, in createTaskIn) (taskOut, error) {
		ws, err := parseWorkspace(in.WorkspaceID)
		if err != nil {
			return taskOut{}, err
		}
		pid, err := parseID(in.ProjectID, "projectId")
		if err != nil {
			return taskOut{}, err
		}
		nt, err := toNewTask(in)
		if err != nil {
			return taskOut{}, err
		}
		v, err := d.Tasks.Create(ctx, actor, ws, project.ID(pid), nt)
		if err != nil {
			return taskOut{}, err
		}
		return toTask(v), nil
	})

	addTool(s, &mcp.Tool{
		Name: "update_task",
		Description: "タスクをキー(例: ABC-123)で指して、タイトル・本文・ステータス・担当者・期限・ラベル・マイルストーン・親のタスクを変え、変えた後のタスクを返す。" +
			"省略した項目は変えない。担当者とラベルは指定すると丸ごと置き換える(今の team の担当を残すなら、get_task の assignees にあるものを含める)。" +
			"statusId・labelIds・assignees は get_workspace_catalog で得た id を使う。duplicate が true のステータスは指定できない。" +
			"milestoneId は、タスクのプロジェクトの list_milestones で得た id を使う(空文字で外す)。" +
			"既存のタスクを子タスクにするときは、子の側を key で指して parentKey に親のキーを渡す(空文字で親から外す)。" +
			"親にできるのは同じプロジェクトの親を持たないタスクだけで、子を持つタスクは子タスクにできない。",
	}, func(ctx context.Context, actor user.ID, in updateTaskIn) (taskOut, error) {
		return updateTask(ctx, d, actor, in)
	})

	addTool(s, &mcp.Tool{
		Name:        "add_comment",
		Description: "タスクをキー(例: ABC-123)で指して、自分としてコメントを書き、書いたコメントを返す。",
	}, func(ctx context.Context, actor user.ID, in addCommentIn) (commentOut, error) {
		ws, key, err := parseTaskKey(in.WorkspaceID, in.Key)
		if err != nil {
			return commentOut{}, err
		}
		body, err := comment.NewBody(in.Body)
		if err != nil {
			return commentOut{}, err
		}
		v, err := d.Tasks.GetByKey(ctx, actor, ws, key)
		if err != nil {
			return commentOut{}, err
		}
		r, err := d.Comments.Create(ctx, actor, ws, v.Task.ID, comment.ID{}, false, body, nil)
		if err != nil {
			return commentOut{}, err
		}
		return toComment(r), nil
	})
}

// addTool は道具を足す。利用者は認証が TokenInfo に置いた本人で、道具のエラーは REST と同じ言い分の isError の
// 結果にする(プロトコルのエラーにしない)。
func addTool[In, Out any](s *mcp.Server, t *mcp.Tool, h func(ctx context.Context, actor user.ID, in In) (Out, error)) {
	mcp.AddTool(s, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		if deadline, ok := ctx.Value(deadlineKey{}).(time.Time); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		u, ok := userFrom(req.Extra.TokenInfo)
		if !ok {
			return nil, zero, toolError(ctx, t.Name, errors.New("mcp: no authenticated user"))
		}
		out, err := h(ctx, u.ID, in)
		if err != nil {
			return nil, zero, toolError(ctx, t.Name, err)
		}
		return nil, out, nil
	})
}

// toolError は err を REST のエラー変換(http/errors.go の classify)と同じ言い分の文にする。400 以外は固定の文で、
// 内部のエラーは原因をログにだけ残す。
func toolError(ctx context.Context, tool string, err error) error {
	switch {
	case errors.Is(err, domain.ErrValidation):
		return errors.New(err.Error())
	case errors.Is(err, domain.ErrForbidden):
		return errors.New("forbidden")
	case errors.Is(err, domain.ErrNotFound):
		return errors.New("not found")
	case errors.Is(err, domain.ErrConflict):
		return errors.New("conflict")
	case errors.Is(err, domain.ErrUnauthenticated):
		return errors.New("invalid or missing token")
	default:
		reqcancel.LogError(ctx, "mcp tool internal error", err, "tool", tool)
		return errInternal
	}
}

func getTask(ctx context.Context, d Deps, actor user.ID, in taskKeyIn) (taskDetailOut, error) {
	ws, key, err := parseTaskKey(in.WorkspaceID, in.Key)
	if err != nil {
		return taskDetailOut{}, err
	}
	v, err := d.Tasks.GetByKey(ctx, actor, ws, key)
	if err != nil {
		return taskDetailOut{}, err
	}
	id := v.Task.ID
	comments, err := d.Comments.List(ctx, actor, ws, id, appcomment.PageRequest{})
	if err != nil {
		return taskDetailOut{}, err
	}
	relations, err := d.Tasks.Relations(ctx, actor, ws, id)
	if err != nil {
		return taskDetailOut{}, err
	}
	prs, err := d.PullRequests.TaskPullRequests(ctx, actor, ws, id)
	// タスクはいま読めたので、ErrNotFound(読んだ後にタスクが消えた・見られなくなった)は紐づいた PR が無いものとして返す。
	if errors.Is(err, domain.ErrNotFound) {
		prs, err = nil, nil
	}
	if err != nil {
		return taskDetailOut{}, err
	}
	out := taskDetailOut{
		Task:         toTask(v),
		Comments:     make([]commentOut, 0, len(comments.Items)),
		Relations:    make([]relationOut, 0, len(relations)),
		PullRequests: make([]pullRequestOut, 0, len(prs)),
	}
	for _, c := range comments.Items {
		out.Comments = append(out.Comments, toComment(c))
	}
	n, err := listbudget.FitLatest(out.Comments, commentBudget)
	if err != nil {
		return taskDetailOut{}, err
	}
	out.Comments = out.Comments[len(out.Comments)-n:]
	out.OmittedComments = comments.Latest(n).Older
	out.CommentsTruncated = out.OmittedComments > 0
	// 相手は相手ごとに 1 回だけ読む(同じ相手との関連が複数あっても、親が関連の相手でも読み直さない)。
	type readResult struct {
		v  apptask.TaskView
		ok bool
	}
	read := make(map[task.ID]readResult)
	for _, r := range relations {
		other, _ := r.CounterpartOf(id)
		got, seen := read[other]
		if !seen && len(read) < maxRelatedReads {
			v, ok, err := readTask(ctx, d, actor, ws, other)
			if err != nil {
				return taskDetailOut{}, err
			}
			got = readResult{v: v, ok: ok}
			read[other] = got
		}
		out.Relations = append(out.Relations, toRelation(r, id, got.v, got.ok))
	}
	if v.Task.HasParent {
		got, seen := read[v.Task.ParentID]
		if !seen {
			pv, ok, err := readTask(ctx, d, actor, ws, v.Task.ParentID)
			if err != nil {
				return taskDetailOut{}, err
			}
			got = readResult{v: pv, ok: ok}
		}
		if got.ok {
			out.Parent = toTaskRef(got.v)
		}
	}
	for _, p := range prs {
		out.PullRequests = append(out.PullRequests, toPullRequest(p))
	}
	return out, nil
}

// commentBudget は get_task の 1 回の結果に入れる comments のバイト数の上限(taskListBudget と同じ理由で小さくする)。
const commentBudget = 256 << 10

// maxRelatedReads は get_task が関連の相手を読み足す(キーとタイトルを付ける)数の上限。相手 1 件ごとに Get(スコープの
// 組み立てとタスクの読み取りで数回の問い合わせ)を呼ぶので、関連の多いタスクでも 1 回の呼び出しの DB の読み取りを抑える。
// ふつうのタスクの関連はこれより十分少ない。超えた相手はキーを付けずに ID だけを返す。
const maxRelatedReads = 50

// readTask は関連先・親のタスクを本人として読む。見られない・消えた(ErrNotFound)は読めなかったとして ok が false。
func readTask(ctx context.Context, d Deps, actor user.ID, ws workspace.ID, id task.ID) (apptask.TaskView, bool, error) {
	v, err := d.Tasks.Get(ctx, actor, ws, id)
	if errors.Is(err, domain.ErrNotFound) {
		return apptask.TaskView{}, false, nil
	}
	if err != nil {
		return apptask.TaskView{}, false, err
	}
	return v, true, nil
}

// updateTask は REST の PATCH と同じく、指定した項目だけを Patch に立てて更新する。ステータスの変更も Patch で行う。
func updateTask(ctx context.Context, d Deps, actor user.ID, in updateTaskIn) (taskOut, error) {
	ws, key, err := parseTaskKey(in.WorkspaceID, in.Key)
	if err != nil {
		return taskOut{}, err
	}
	var p apptask.Patch
	if in.Title != nil {
		if p.Title, err = task.NewTitle(*in.Title); err != nil {
			return taskOut{}, err
		}
		p.SetTitle = true
	}
	if in.Body != nil {
		if p.Body, err = task.NewBody(*in.Body); err != nil {
			return taskOut{}, err
		}
		p.SetBody = true
	}
	if p.Fields, err = toFields(in.StatusID, in.DueDate, in.MilestoneID, in.LabelIDs, in.Assignees); err != nil {
		return taskOut{}, err
	}
	var parentKey task.Key
	if in.ParentKey != nil {
		p.SetParent = true
		if *in.ParentKey != "" {
			if parentKey, err = task.ParseKey(*in.ParentKey); err != nil {
				return taskOut{}, err
			}
			p.HasParent = true
		}
	}
	v, err := d.Tasks.GetByKey(ctx, actor, ws, key)
	if err != nil {
		return taskOut{}, err
	}
	if p.HasParent {
		parent, err := d.Tasks.GetByKey(ctx, actor, ws, parentKey)
		// 更新するタスクが無いとき(not found)と区別できるよう、入力で参照する ID の不在と同じ検証エラーにする。
		if errors.Is(err, domain.ErrNotFound) {
			return taskOut{}, fmt.Errorf("%w: unknown parentKey", domain.ErrValidation)
		}
		if err != nil {
			return taskOut{}, err
		}
		p.Parent = parent.Task.ID
	}
	v, err = d.Tasks.Update(ctx, actor, ws, v.Task.ID, p)
	if err != nil {
		return taskOut{}, err
	}
	return toTask(v), nil
}

// toFilter は list_tasks の入力を条件にする。noDue と期限の範囲は一緒に指定できない。
func toFilter(in listTasksIn) (task.Filter, error) {
	statuses := make([]status.ID, 0, len(in.StatusIDs))
	for _, raw := range in.StatusIDs {
		id, err := parseID(raw, "statusIds")
		if err != nil {
			return task.Filter{}, err
		}
		statuses = append(statuses, status.ID(id))
	}
	labels := make([]label.ID, 0, len(in.LabelIDs))
	for _, raw := range in.LabelIDs {
		id, err := parseID(raw, "labelIds")
		if err != nil {
			return task.Filter{}, err
		}
		labels = append(labels, label.ID(id))
	}
	assignees := make([]task.Assignee, 0, len(in.Assignees))
	for _, a := range in.Assignees {
		kind, err := task.ParseAssigneeKind(a.Kind)
		if err != nil {
			return task.Filter{}, err
		}
		id, err := parseID(a.ID, "assignees.id")
		if err != nil {
			return task.Filter{}, err
		}
		assignees = append(assignees, task.Assignee{Kind: kind, ID: id})
	}
	due, err := toDueCondition(in.DueFrom, in.DueTo, in.NoDue)
	if err != nil {
		return task.Filter{}, err
	}
	return task.NewFilter(statuses, assignees, labels, due), nil
}

func toDueCondition(rawFrom, rawTo string, noDue bool) (task.DueCondition, error) {
	if noDue {
		if rawFrom != "" || rawTo != "" {
			return task.DueCondition{}, fmt.Errorf("%w: noDue cannot be combined with dueFrom or dueTo", domain.ErrValidation)
		}
		return task.NoDue(), nil
	}
	var from, to calendar.Date
	var err error
	if rawFrom != "" {
		if from, err = calendar.ParseDate(rawFrom); err != nil {
			return task.DueCondition{}, err
		}
	}
	if rawTo != "" {
		if to, err = calendar.ParseDate(rawTo); err != nil {
			return task.DueCondition{}, err
		}
	}
	return task.DueBetween(from, rawFrom != "", to, rawTo != "")
}

func toNewTask(in createTaskIn) (apptask.NewTask, error) {
	title, err := task.NewTitle(in.Title)
	if err != nil {
		return apptask.NewTask{}, err
	}
	body, err := task.NewBody(in.Body)
	if err != nil {
		return apptask.NewTask{}, err
	}
	f, err := toFields(in.StatusID, in.DueDate, in.MilestoneID, in.LabelIDs, in.Assignees)
	if err != nil {
		return apptask.NewTask{}, err
	}
	return apptask.NewTask{Title: title, Body: body, Fields: f}, nil
}

// toFields は指定された項目だけを立てた Fields を作る。nil(省略)は変えない。期限とマイルストーンの空文字は外す。
// ラベルと担当者は指定すると丸ごと置き換える(空の配列で全部外す)。
func toFields(statusID, due, milestoneID *string, labels []string, assignees []assigneeIn) (apptask.Fields, error) {
	var f apptask.Fields
	if statusID != nil {
		id, err := parseID(*statusID, "statusId")
		if err != nil {
			return apptask.Fields{}, err
		}
		f.Status, f.SetStatus = status.ID(id), true
	}
	if due != nil {
		f.SetDue = true
		if *due != "" {
			d, err := calendar.ParseDate(*due)
			if err != nil {
				return apptask.Fields{}, err
			}
			f.Due, f.HasDue = d, true
		}
	}
	if milestoneID != nil {
		f.SetMilestone = true
		if *milestoneID != "" {
			id, err := parseID(*milestoneID, "milestoneId")
			if err != nil {
				return apptask.Fields{}, err
			}
			f.Milestone, f.HasMilestone = project.MilestoneID(id), true
		}
	}
	if labels != nil {
		f.Labels, f.SetLabels = make([]label.ID, 0, len(labels)), true
		for _, raw := range labels {
			id, err := parseID(raw, "labelIds")
			if err != nil {
				return apptask.Fields{}, err
			}
			f.Labels = append(f.Labels, label.ID(id))
		}
	}
	if assignees != nil {
		f.Assignees, f.SetAssignees = make([]task.Assignee, 0, len(assignees)), true
		for _, a := range assignees {
			kind, err := task.ParseAssigneeKind(a.Kind)
			if err != nil {
				return apptask.Fields{}, err
			}
			id, err := parseID(a.ID, "assignees.id")
			if err != nil {
				return apptask.Fields{}, err
			}
			f.Assignees = append(f.Assignees, task.Assignee{Kind: kind, ID: id})
		}
	}
	return f, nil
}

func parseID(raw, field string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("%w: %s must be a UUID", domain.ErrValidation, field)
	}
	return id, nil
}

func parseWorkspace(raw string) (workspace.ID, error) {
	id, err := parseID(raw, "workspaceId")
	return workspace.ID(id), err
}

func parseTaskKey(rawWS, rawKey string) (workspace.ID, task.Key, error) {
	ws, err := parseWorkspace(rawWS)
	if err != nil {
		return workspace.ID{}, task.Key{}, err
	}
	key, err := task.ParseKey(rawKey)
	if err != nil {
		return workspace.ID{}, task.Key{}, err
	}
	return ws, key, nil
}

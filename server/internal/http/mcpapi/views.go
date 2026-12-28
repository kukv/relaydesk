package mcpapi

import (
	"time"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// 道具の結果の形。REST(api/openapi.yaml)の同じ資源の項目名に揃える。null は出さない(出力のスキーマに合わない):
// 値の無い省略できる項目(期限・本文・説明・親など)は項目ごと出さず(omitempty)、一覧は長さ 0 の非 nil スライスで作る。
// 真偽値と数は値の無いときも出す。日時は RFC 3339、日付は YYYY-MM-DD の文字列。

type workspaceOut struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type workspacesOut struct {
	Workspaces []workspaceOut `json:"workspaces"`
}

type projectOut struct {
	ID          string `json:"id"`
	Key         string `json:"key" jsonschema:"タスクのキーの接頭辞(例: ABC-123 の ABC)"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
	Visibility  string `json:"visibility"`
	Archived    bool   `json:"archived"`
	MyRole      string `json:"myRole" jsonschema:"このプロジェクトでの自分の役割"`
}

type projectsOut struct {
	Projects []projectOut `json:"projects"`
}

type milestoneOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type milestonesOut struct {
	Milestones []milestoneOut `json:"milestones"`
}

type principalOut struct {
	Kind string `json:"kind" jsonschema:"user(人)または agent(エージェント)"`
	ID   string `json:"id"`
}

type assigneeOut struct {
	Kind string `json:"kind" jsonschema:"user(人)・team(チーム)・agent(エージェント)のいずれか"`
	ID   string `json:"id"`
}

// issueOut はタスクの取り込み元の GitHub の Issue。
type issueOut struct {
	RepositoryFullName string `json:"repositoryFullName" jsonschema:"owner/repo"`
	Number             int    `json:"number"`
	URL                string `json:"url"`
}

type pullRequestCountsOut struct {
	Open   int `json:"open"`
	Draft  int `json:"draft"`
	Merged int `json:"merged"`
	Closed int `json:"closed"`
}

// taskSummaryOut は一覧の 1 件。本文は持たない(get_task で読む)。
type taskSummaryOut struct {
	ID                string               `json:"id"`
	Key               string               `json:"key" jsonschema:"タスクのキー(例: ABC-123)"`
	ProjectID         string               `json:"projectId"`
	Title             string               `json:"title"`
	StatusID          string               `json:"statusId" jsonschema:"ステータスの ID(名前は get_workspace_catalog で引く)"`
	StartDate         string               `json:"startDate,omitempty" jsonschema:"開始日(YYYY-MM-DD)。無ければ項目ごと無い"`
	DueDate           string               `json:"dueDate,omitempty" jsonschema:"期限(YYYY-MM-DD)。無ければ項目ごと無い"`
	LabelIDs          []string             `json:"labelIds"`
	Assignees         []assigneeOut        `json:"assignees"`
	MilestoneID       string               `json:"milestoneId,omitempty" jsonschema:"マイルストーンの ID(名前は list_milestones で引く)。無ければ項目ごと無い"`
	ParentID          string               `json:"parentId,omitempty" jsonschema:"子タスクなら親のタスクの ID"`
	Issue             *issueOut            `json:"issue,omitempty" jsonschema:"GitHub の Issue から取り込んだタスクなら取り込み元"`
	PullRequestCounts pullRequestCountsOut `json:"pullRequestCounts"`
	CreatedBy         principalOut         `json:"createdBy" jsonschema:"タスクを作った人またはエージェント"`
	CreatedAt         string               `json:"createdAt"`
	UpdatedAt         string               `json:"updatedAt"`
}

// taskOut は 1 件を読む・書く道具の結果。
type taskOut struct {
	taskSummaryOut
	Body string `json:"body,omitempty" jsonschema:"本文(Markdown)。空なら項目ごと無い"`
}

type commentOut struct {
	ID        string        `json:"id"`
	ParentID  string        `json:"parentId,omitempty" jsonschema:"返信なら親のコメントの ID"`
	Author    *principalOut `json:"author,omitempty" jsonschema:"書いた人。ルールが書いたコメントには無い"`
	RuleID    string        `json:"ruleId,omitempty" jsonschema:"ルールが書いたコメントならそのルールの ID"`
	Body      string        `json:"body,omitempty" jsonschema:"本文(Markdown)。消したコメントには無い"`
	Deleted   bool          `json:"deleted"`
	EditedAt  string        `json:"editedAt,omitempty" jsonschema:"編集した日時。編集していなければ無い"`
	CreatedAt string        `json:"createdAt"`
}

type relationOut struct {
	ID        string `json:"id"`
	Kind      string `json:"kind" jsonschema:"duplicate(重複)・blocks(ブロック)・related(関連)・cloned(複製)。duplicate・blocks・cloned は direction が outgoing なら、このタスクが相手の重複・相手をブロック・相手の複製"`
	Direction string `json:"direction" jsonschema:"outgoing(このタスクから相手へ)または incoming(相手からこのタスクへ)"`
	TaskID    string `json:"taskId" jsonschema:"相手のタスクの ID"`
	TaskKey   string `json:"taskKey,omitempty" jsonschema:"相手のタスクのキー(get_task に渡せる)。相手を読めなかったとき、または相手が多くて読み足さなかったとき(51 件目の相手から)は無い。taskId はいつもある"`
	TaskTitle string `json:"taskTitle,omitempty" jsonschema:"相手のタスクのタイトル。taskKey と同じく、読めなかったとき・読み足さなかったとき(51 件目の相手から)は無い"`
}

// taskRefOut はほかのタスク(親)を指す。key を get_task に渡して読める。
type taskRefOut struct {
	ID    string `json:"id"`
	Key   string `json:"key" jsonschema:"タスクのキー(get_task に渡せる)"`
	Title string `json:"title"`
}

type pullRequestOut struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	State      string `json:"state" jsonschema:"open・draft・merged・closed のいずれか"`
	Kind       string `json:"kind" jsonschema:"紐づけの種類。closes(マージするとこのタスクを閉じる)または refs(参照するだけ)"`
	Review     string `json:"review" jsonschema:"none・approved・changes_requested のいずれか"`
	CI         string `json:"ci" jsonschema:"none・pending・success・failure のいずれか"`
	UpdatedAt  string `json:"updatedAt"`
}

type taskDetailOut struct {
	Task     taskOut      `json:"task"`
	Parent   *taskRefOut  `json:"parent,omitempty" jsonschema:"子タスクなら親のタスク。親を読めなかったときは無い(task の parentId は残る)"`
	Comments []commentOut `json:"comments" jsonschema:"コメント(作成の古い順)。多いときは新しいものだけ"`
	// 件数かバイト数の上限で古いコメントを省いたときだけ立てる。
	CommentsTruncated bool             `json:"commentsTruncated" jsonschema:"true なら、ここに載せていない古いコメントがある"`
	OmittedComments   int              `json:"omittedComments,omitempty" jsonschema:"省いた古いコメントの件数。省いていなければ無い"`
	Relations         []relationOut    `json:"relations"`
	PullRequests      []pullRequestOut `json:"pullRequests"`
}

type statusOut struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Category  string `json:"category" jsonschema:"分類(backlog・not_started・in_progress・on_hold・in_review・done・canceled)"`
	Duplicate bool   `json:"duplicate" jsonschema:"重複扱いのステータスなら true。create_task・update_task の statusId には指定できない(重複元の指定が要るため)"`
}

type labelOut struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type memberOut struct {
	Kind        string `json:"kind" jsonschema:"user(人)または agent(エージェント)。担当者の kind にそのまま使える"`
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
}

type catalogOut struct {
	Statuses []statusOut `json:"statuses"`
	Labels   []labelOut  `json:"labels"`
	Members  []memberOut `json:"members"`
}

type searchTaskOut struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
}

type searchCommentOut struct {
	ID        string `json:"id"`
	TaskKey   string `json:"taskKey"`
	TaskTitle string `json:"taskTitle"`
	Excerpt   string `json:"excerpt"`
	CreatedAt string `json:"createdAt"`
}

type searchOut struct {
	Tasks    []searchTaskOut    `json:"tasks"`
	Comments []searchCommentOut `json:"comments"`
}

func timestamp(t time.Time) string { return t.Format(time.RFC3339) }

func dateString(d calendar.Date, ok bool) string {
	if !ok {
		return ""
	}
	return d.String()
}

func toWorkspace(ws workspace.Workspace) workspaceOut {
	return workspaceOut{ID: ws.ID.String(), Name: ws.Name.String(), Description: ws.Description.String()}
}

func toProject(v appproject.View) projectOut {
	p := v.Project
	return projectOut{
		ID: p.ID.String(), Key: p.Key.String(), Name: p.Name.String(), Description: p.Description.String(),
		Status: string(p.Status), Visibility: string(p.Visibility), Archived: p.IsArchived(), MyRole: string(v.MyRole),
	}
}

func toMilestones(ms []project.Milestone) milestonesOut {
	out := milestonesOut{Milestones: make([]milestoneOut, 0, len(ms))}
	for _, m := range ms {
		out.Milestones = append(out.Milestones, milestoneOut{ID: m.ID.String(), Name: m.Name.String()})
	}
	return out
}

func toTask(v apptask.TaskView) taskOut {
	return taskOut{
		taskSummaryOut: toTaskSummary(apptask.SummaryView{
			Task: task.Summary(v.Task), Key: v.Key, Properties: v.Properties, PullRequests: v.PullRequests,
			CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
		}),
		Body: v.Task.Body.String(),
	}
}

func toTaskSummary(v apptask.SummaryView) taskSummaryOut {
	t := v.Task
	labels := make([]string, 0, len(t.Labels))
	for _, id := range t.Labels {
		labels = append(labels, id.String())
	}
	assignees := make([]assigneeOut, 0, len(t.Assignees))
	for _, a := range t.Assignees {
		assignees = append(assignees, assigneeOut{Kind: string(a.Kind), ID: a.ID.String()})
	}
	out := taskSummaryOut{
		ID: t.ID.String(), Key: v.Key.String(), ProjectID: t.ProjectID.String(), Title: t.Title.String(),
		StatusID: t.StatusID.String(), StartDate: dateString(t.Period.Start()), DueDate: dateString(t.Period.End()),
		LabelIDs: labels, Assignees: assignees, CreatedBy: toPrincipal(t.CreatedBy),
		PullRequestCounts: pullRequestCountsOut{
			Open: v.PullRequests.Open, Draft: v.PullRequests.Draft, Merged: v.PullRequests.Merged, Closed: v.PullRequests.Closed,
		},
		CreatedAt: timestamp(v.CreatedAt), UpdatedAt: timestamp(v.UpdatedAt),
	}
	if t.HasMilestone {
		out.MilestoneID = t.MilestoneID.String()
	}
	if t.HasParent {
		out.ParentID = t.ParentID.String()
	}
	if t.HasIssue {
		out.Issue = &issueOut{RepositoryFullName: t.Issue.RepositoryName(), Number: t.Issue.Number(), URL: t.Issue.URL()}
	}
	return out
}

func toPrincipal(p principal.Principal) principalOut {
	return principalOut{Kind: string(p.Kind), ID: p.ID.String()}
}

func toTasks(vs []apptask.SummaryView) []taskSummaryOut {
	out := make([]taskSummaryOut, 0, len(vs))
	for _, v := range vs {
		out = append(out, toTaskSummary(v))
	}
	return out
}

func toComment(r appcomment.CommentRecord) commentOut {
	c := r.Comment
	out := commentOut{ID: c.ID.String(), Body: c.Body.String(), Deleted: c.Deleted, CreatedAt: timestamp(r.CreatedAt)}
	if c.ByRule() {
		out.RuleID = c.Rule.String()
	} else {
		a := toPrincipal(c.Author)
		out.Author = &a
	}
	if c.HasParent {
		out.ParentID = c.ParentID.String()
	}
	if !c.EditedAt.IsZero() {
		out.EditedAt = timestamp(c.EditedAt)
	}
	return out
}

// toRelation は関連を、タスク id から見た向きと相手の ID で表す。相手を読めたとき(ok)だけ、相手 v のキーとタイトルを足す。
func toRelation(r task.Relation, id task.ID, v apptask.TaskView, ok bool) relationOut {
	other, outgoing := r.CounterpartOf(id)
	dir := "incoming"
	if outgoing {
		dir = "outgoing"
	}
	out := relationOut{ID: r.ID.String(), Kind: string(r.Kind), Direction: dir, TaskID: other.String()}
	if ok {
		out.TaskKey, out.TaskTitle = v.Key.String(), v.Task.Title.String()
	}
	return out
}

func toTaskRef(v apptask.TaskView) *taskRefOut {
	return &taskRefOut{ID: v.Task.ID.String(), Key: v.Key.String(), Title: v.Task.Title.String()}
}

func toPullRequest(v appgithub.PullRequestView) pullRequestOut {
	p := v.PullRequest
	state := string(p.State)
	if p.State.IsOpen() && p.Draft {
		state = "draft"
	}
	return pullRequestOut{
		Repository: p.RepositoryName, Number: p.Number, Title: p.Title, URL: p.URL, State: state, Kind: string(v.Kind),
		Review: string(p.Review), CI: string(v.CI), UpdatedAt: timestamp(p.UpdatedAt),
	}
}

func toCatalog(sts []status.Status, ls []label.Label, ws workspace.Workspace) catalogOut {
	out := catalogOut{
		Statuses: make([]statusOut, 0, len(sts)), Labels: make([]labelOut, 0, len(ls)), Members: make([]memberOut, 0, len(ws.Members)),
	}
	for _, s := range sts {
		out.Statuses = append(out.Statuses, statusOut{ID: s.ID.String(), Name: s.Name.String(), Category: string(s.Category), Duplicate: s.Duplicate})
	}
	for _, l := range ls {
		out.Labels = append(out.Labels, labelOut{ID: l.ID.String(), Name: l.Name.String(), Color: l.Color.String()})
	}
	for _, m := range ws.Members {
		// メンバーは担当者の候補なので、サービスアカウント(自動化)と閲覧者は出さない(web の担当者の候補と同じ)。
		if m.IsServiceAccount() || m.Role.IsViewer() {
			continue
		}
		out.Members = append(out.Members, memberOut{
			Kind: string(m.Principal.Kind), ID: m.Principal.ID.String(), DisplayName: m.DisplayName.String(), Role: string(m.Role),
		})
	}
	return out
}

func toSearch(res appsearch.Result) searchOut {
	out := searchOut{Tasks: make([]searchTaskOut, 0, len(res.Tasks)), Comments: make([]searchCommentOut, 0, len(res.Comments))}
	for _, t := range res.Tasks {
		out.Tasks = append(out.Tasks, searchTaskOut{
			ID: t.TaskID.String(), Key: t.Key.String(), ProjectID: t.ProjectID.String(), Title: t.Title.String(), UpdatedAt: timestamp(t.UpdatedAt),
		})
	}
	for _, c := range res.Comments {
		out.Comments = append(out.Comments, searchCommentOut{
			ID: c.CommentID.String(), TaskKey: c.Key.String(), TaskTitle: c.TaskTitle.String(), Excerpt: c.Excerpt, CreatedAt: timestamp(c.CreatedAt),
		})
	}
	return out
}

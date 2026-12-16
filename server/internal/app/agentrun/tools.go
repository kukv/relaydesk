package appagentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ErrTaskUnavailable は run のエージェントがタスクを見られなくなった(消された・見えないプロジェクトへ移された・
// 参加者から外された)ことを表す。Tools.Run が返し、Executor は run を task_unavailable で中止にする。
var ErrTaskUnavailable = errors.New("agent run: task unavailable")

// TaskActions はエージェントとしてタスクを読み書きする(apptask.Service が満たす)。
type TaskActions interface {
	ReadAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) (apptask.TaskView, []task.Task, error)
	UpdateAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, patch apptask.Patch) (apptask.TaskView, error)
}

// CommentActions はエージェントとしてコメントを読み書きする(appcomment.Service が満たす)。
type CommentActions interface {
	ListAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) ([]appcomment.CommentRecord, error)
	PostAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body) (appcomment.CommentRecord, error)
}

// StatusLister はワークスペースのステータスを並び順に読む(ステータスの Repository が満たす)。
type StatusLister interface {
	LoadSet(ctx context.Context, scope access.WorkspaceScope) (status.Set, error)
}

// AgentScoper はエージェントのワークスペースのスコープを作る(appworkspace.Service が満たす)。
type AgentScoper interface {
	AgentScope(ctx context.Context, ws workspace.ID, a agent.ID) (access.WorkspaceScope, error)
}

// ToolsDeps は Tools が使うもの。
type ToolsDeps struct {
	Tasks    TaskActions
	Comments CommentActions
	Statuses StatusLister
	Scopes   AgentScoper
	Names    NameResolver

	// 以下は作業場所の道具のためのもの。Sandbox が nil なら作業場所の道具を渡さない(タスクとコメントの道具だけ)。
	Sandbox   Sandbox
	GitHub    GitHubAPIs
	WorkRepos WorkRepoLister
	Runs      Repository
	// DefaultImage はリポジトリにイメージが無いときの作業場所のイメージ。
	DefaultImage string
	Tx           app.TxRunner
	// TaskKeys は PR の文と push したブランチ名のキーがワークスペースのタスクに当たるかを探す(create_pull_request が、
	// ほかのタスクを閉じる PR を断るのに使う)。
	TaskKeys TaskKeyFinder
	// PullRequests はタスクに紐づいた PR を読む(PR を読む道具と、登録していないリポジトリを紐づいた PR から引くのに使う)。
	PullRequests PullRequestReader
	// Repos は登録していない、紐づいた PR のリポジトリのインストールを引く。
	Repos RepoResolver
}

// TaskKeyFinder はワークスペース ws のタスクをキーで探す(apptask.Service が満たす)。GitHub の取り込みが PR を
// タスクに紐づけるのと同じ探し方で、エージェントの可視性では絞らない。無ければ (_, false, nil)。トランザクションの
// 中で呼ぶ。
type TaskKeyFinder interface {
	FindForPullRequest(ctx context.Context, ws workspace.ID, key task.Key) (appgithub.LinkedTask, bool, error)
}

// Tools はエージェントに渡す道具(read_task・post_comment・update_task・ask_question・propose_subtasks と、作業場所の道具)。どの
// 道具も run のタスクだけを扱い、タスクの ID を入力に取らない。削除の道具は無い。
type Tools struct {
	tasks    TaskActions
	comments CommentActions
	statuses StatusLister
	scopes   AgentScoper
	names    NameResolver

	sandbox      Sandbox
	github       GitHubAPIs
	workRepos    WorkRepoLister
	runs         Repository
	defaultImage string
	tx           app.TxRunner
	taskKeys     TaskKeyFinder
	pullRequests PullRequestReader
	repos        RepoResolver
}

func NewTools(d ToolsDeps) *Tools {
	return &Tools{
		tasks: d.Tasks, comments: d.Comments, statuses: d.Statuses, scopes: d.Scopes, names: d.Names,
		sandbox: d.Sandbox, github: d.GitHub, workRepos: d.WorkRepos, runs: d.Runs, defaultImage: d.DefaultImage, tx: d.Tx,
		taskKeys: d.TaskKeys, pullRequests: d.PullRequests, repos: d.Repos,
	}
}

const (
	toolReadTask    = "read_task"
	toolPostComment = "post_comment"
	toolUpdateTask  = "update_task"

	// maxSummaryLength はタイムラインに出す要約の上限(文字数)。
	maxSummaryLength = 200
	// maxErrorInSummary は失敗の要約に入れるエラーの文の上限(文字数)。
	maxErrorInSummary = 100
	// maxToolNameLength は結果に残す道具の名前の上限(文字数)。知らない名前はモデルが決めるので長さが分からない。
	maxToolNameLength = 64
	// unknownName は表示名を引けない相手の名前。
	unknownName = "(不明)"
)

// Specs はモデルに渡す道具の定義を、決まった順に返す(プロンプトキャッシュのため、呼ぶたびに同じ内容)。
func (t *Tools) Specs() []ToolSpec {
	assignee := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind": map[string]any{"type": "string", "enum": []string{"user", "team", "agent"}, "description": "担当者の種類"},
			"id":   map[string]any{"type": "string", "description": "担当者の ID(read_task の assignees などが出す id)"},
		},
		"required":             []string{"kind", "id"},
		"additionalProperties": false,
	}
	specs := []ToolSpec{
		{
			Name:        toolReadTask,
			Description: "依頼されたタスクを読む。キー・タイトル・本文・ステータス・選べるステータスの名前・担当者・子タスク・コメントを JSON で返す。本文とコメントのメンションは @名前 になっている。",
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name:        toolPostComment,
			Description: "依頼されたタスクにコメントを書く。本文は Markdown。最後の応答もコメントになるので、作業の途中で残したいことがあるときだけ使う。@名前 と書いてもメンションにはならないので書かない(依頼者へは最後の応答のコメントで自動でメンションする)。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"body": map[string]any{"type": "string", "description": "コメントの本文(Markdown。空にできない)"},
				},
				"required":             []string{"body"},
				"additionalProperties": false,
			},
		},
		{
			Name:        toolUpdateTask,
			Description: "依頼されたタスクを変える。指定した項目だけを変える。ステータスは read_task の statuses にある名前で指定する。担当者は足す・外す相手を {kind, id} で指定する。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title":           map[string]any{"type": "string", "description": "新しいタイトル"},
					"body":            map[string]any{"type": "string", "description": "新しい本文(Markdown。今の本文を置き換える)"},
					"status":          map[string]any{"type": "string", "description": "新しいステータスの名前"},
					"addAssignees":    map[string]any{"type": "array", "items": assignee, "description": "足す担当者"},
					"removeAssignees": map[string]any{"type": "array", "items": assignee, "description": "外す担当者"},
				},
				"additionalProperties": false,
			},
		},
		askQuestionSpec(),
		proposeSubtasksSpec(),
	}
	if t.sandbox != nil {
		specs = append(specs, sandboxSpecs()...)
	}
	return specs
}

// toolInputError はモデルの入力が使えない(知らない道具・壊れた JSON・知らないステータス・変える項目が無い)こと。
// 結果を is_error にして run は続ける。
type toolInputError struct{ msg string }

func (e toolInputError) Error() string { return e.msg }

// External は道具 name が時間のかかる道具(作業場所と GitHub の API)かを返す。タスクとコメントの道具と、DB だけを読む
// list_repositories・list_pull_requests は違う。
func (t *Tools) External(name string) bool {
	return t.sandbox != nil && slices.Contains(externalTools, name)
}

// Run はモデルが求めた道具を run r のタスクに対して動かし、結果を返す(StepSeq は呼び出し元が決める)。
// 入力の誤りは IsError の結果にして error は nil。External な道具のほかの失敗は分けずにそのまま返す(Executor が
// 決める)。それ以外の道具では、エージェントがタスクを見られない(ErrNotFound)なら ErrTaskUnavailable を返し、
// ほかのドメインエラーは IsError の結果にして error は nil、それ以外の失敗(DB など)はそのまま返す。ask_question と
// propose_subtasks は、入力が正しければ *ReplyWaitRequest を返す。
func (t *Tools) Run(ctx context.Context, r agentrun.Run, call ToolCall) (agentrun.ToolResult, error) {
	content, summary, handled, err := t.runSandboxTool(ctx, r, call)
	if !handled {
		content, summary, err = t.runTaskTool(ctx, r, call)
	}
	res := agentrun.ToolResult{RunID: r.ID, ToolUseID: call.ID, Tool: truncate(call.Name, maxToolNameLength)}
	var (
		inputErr toolInputError
		wait     *ReplyWaitRequest
	)
	switch {
	case err == nil:
		res.Content, res.Summary = content, truncate(summary, maxSummaryLength)
		return res, nil
	case errors.As(err, &inputErr):
		// 下で is_error にする。
	case t.External(call.Name), errors.As(err, &wait):
		return agentrun.ToolResult{}, err
	case errors.Is(err, domain.ErrNotFound):
		return agentrun.ToolResult{}, ErrTaskUnavailable
	case errors.Is(err, domain.ErrValidation), errors.Is(err, domain.ErrForbidden), errors.Is(err, domain.ErrConflict):
		// 下で is_error にする。
	default:
		return agentrun.ToolResult{}, err
	}
	res.IsError = true
	res.Content = "失敗しました: " + err.Error()
	res.Summary = truncate(res.Tool+" が失敗: "+truncate(err.Error(), maxErrorInSummary), maxSummaryLength)
	return res, nil
}

// runTaskTool はタスクとコメントの道具を動かし、結果の文と要約を返す。
func (t *Tools) runTaskTool(ctx context.Context, r agentrun.Run, call ToolCall) (content, summary string, err error) {
	switch call.Name {
	case toolReadTask:
		content, err = t.readTask(ctx, r, call.Input)
		summary = "タスクを読んだ"
	case toolPostComment:
		content, err = t.postComment(ctx, r, call.Input)
		summary = "コメントを書いた"
	case toolUpdateTask:
		var changed []string
		changed, err = t.updateTask(ctx, r, call.Input)
		summary = "タスクを変えた(" + strings.Join(changed, "、") + ")"
		content = "タスクを変えました(" + strings.Join(changed, "、") + ")。"
	case toolAskQuestion:
		err = askQuestion(call.Input)
	case toolProposeSubtasks:
		err = proposeSubtasks(call.Input)
	default:
		names := make([]string, 0, len(sandboxTools)+5)
		for _, s := range t.Specs() {
			names = append(names, s.Name)
		}
		err = toolInputError{msg: "知らない道具です。" + strings.Join(names, "・") + " のどれかを使ってください"}
	}
	return content, summary, err
}

// decodeInput は道具の入力の JSON を v に読む。知らない項目・型の違い・壊れた JSON・続きのある JSON は
// toolInputError。空の入力は {} として読む。
func decodeInput(raw json.RawMessage, v any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return toolInputError{msg: "入力が道具のスキーマに合いません(知らない項目・型の違い・壊れた JSON)"}
	}
	if !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		return toolInputError{msg: "入力が道具のスキーマに合いません(JSON の後に続きがある)"}
	}
	return nil
}

// ref は read_task が出す人・チーム・エージェント。
type ref struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type childView struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type commentView struct {
	Author ref    `json:"author"`
	At     string `json:"at"`
	Body   string `json:"body"`
}

type taskOutput struct {
	Key       string        `json:"key"`
	Title     string        `json:"title"`
	Body      string        `json:"body"`
	Status    string        `json:"status"`
	Statuses  []string      `json:"statuses"`
	Assignees []ref         `json:"assignees"`
	Children  []childView   `json:"children"`
	Comments  []commentView `json:"comments"`
}

func (t *Tools) readTask(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, error) {
	if err := decodeInput(input, &struct{}{}); err != nil {
		return "", err
	}
	v, children, err := t.tasks.ReadAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return "", err
	}
	recs, err := t.comments.ListAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return "", err
	}
	set, err := t.statusSet(ctx, r)
	if err != nil {
		return "", err
	}
	comments := make([]appcomment.CommentRecord, 0, len(recs))
	for _, c := range recs {
		if !c.Comment.Deleted {
			comments = append(comments, c)
		}
	}

	bodies := []string{v.Task.Body.String()}
	var ps []principal.Principal
	var ts []team.ID
	for _, a := range v.Task.Assignees {
		if a.Kind.IsTeam() {
			ts = append(ts, team.ID(a.ID))
		} else {
			ps = append(ps, principal.Principal{Kind: principal.Kind(a.Kind), ID: a.ID})
		}
	}
	for _, c := range comments {
		ps = append(ps, c.Comment.Author)
		bodies = append(bodies, c.Comment.Body.String())
	}
	mps, mts := mentionTargets(bodies...)
	people, teams, err := t.names.Names(ctx, r.WorkspaceID, append(ps, mps...), append(ts, mts...))
	if err != nil {
		return "", err
	}

	statusName := func(id status.ID) string {
		if s, ok := set.Find(id); ok {
			return s.Name.String()
		}
		return unknownName
	}
	out := taskOutput{
		Key:       v.Key.String(),
		Title:     v.Task.Title.String(),
		Body:      renderMentions(v.Task.Body.String(), people, teams),
		Status:    statusName(v.Task.StatusID),
		Statuses:  make([]string, 0, len(set.Statuses)),
		Assignees: make([]ref, 0, len(v.Task.Assignees)),
		Children:  make([]childView, 0, len(children)),
		Comments:  make([]commentView, 0, len(comments)),
	}
	for _, s := range set.Statuses {
		out.Statuses = append(out.Statuses, s.Name.String())
	}
	for _, a := range v.Task.Assignees {
		name, ok := "", false
		if a.Kind.IsTeam() {
			name, ok = teams[team.ID(a.ID)]
		} else {
			name, ok = people[principal.Principal{Kind: principal.Kind(a.Kind), ID: a.ID}]
		}
		if !ok {
			name = unknownName
		}
		out.Assignees = append(out.Assignees, ref{Kind: string(a.Kind), ID: a.ID.String(), Name: name})
	}
	for _, c := range children {
		out.Children = append(out.Children, childView{
			Key: task.NewKey(v.Key.Project(), c.Number).String(), Title: c.Title.String(), Status: statusName(c.StatusID),
		})
	}
	for _, c := range comments {
		name, ok := people[c.Comment.Author]
		if !ok {
			name = unknownName
		}
		out.Comments = append(out.Comments, commentView{
			Author: ref{Kind: string(c.Comment.Author.Kind), ID: c.Comment.Author.ID.String(), Name: name},
			At:     c.CreatedAt.UTC().Format(time.RFC3339),
			Body:   renderMentions(c.Comment.Body.String(), people, teams),
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return "", fmt.Errorf("encode read_task output: %w", err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

type postCommentInput struct {
	Body *string `json:"body"`
}

func (t *Tools) postComment(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, error) {
	var in postCommentInput
	if err := decodeInput(input, &in); err != nil {
		return "", err
	}
	if in.Body == nil {
		return "", toolInputError{msg: "body が要ります"}
	}
	body, err := comment.NewBody(*in.Body)
	if err != nil {
		return "", err
	}
	if _, err := t.comments.PostAsAgent(ctx, r, r.TaskID, body); err != nil {
		return "", err
	}
	return "コメントを書きました。", nil
}

type assigneeInput struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type updateTaskInput struct {
	Title           *string         `json:"title"`
	Body            *string         `json:"body"`
	Status          *string         `json:"status"`
	AddAssignees    []assigneeInput `json:"addAssignees"`
	RemoveAssignees []assigneeInput `json:"removeAssignees"`
}

// updateTask は入力のとおりにタスクを変え、変えた項目の名前を決まった順(タイトル・本文・ステータス・担当者)に返す。
func (t *Tools) updateTask(ctx context.Context, r agentrun.Run, input json.RawMessage) ([]string, error) {
	var in updateTaskInput
	if err := decodeInput(input, &in); err != nil {
		return nil, err
	}
	var patch apptask.Patch
	var changed []string
	if in.Title != nil {
		title, err := task.NewTitle(*in.Title)
		if err != nil {
			return nil, err
		}
		patch.Title, patch.SetTitle = title, true
		changed = append(changed, "タイトル")
	}
	if in.Body != nil {
		body, err := task.NewBody(*in.Body)
		if err != nil {
			return nil, err
		}
		patch.Body, patch.SetBody = body, true
		changed = append(changed, "本文")
	}
	add, err := parseAssignees(in.AddAssignees)
	if err != nil {
		return nil, err
	}
	remove, err := parseAssignees(in.RemoveAssignees)
	if err != nil {
		return nil, err
	}
	if in.Status != nil {
		id, err := t.statusByName(ctx, r, *in.Status)
		if err != nil {
			return nil, err
		}
		patch.Status, patch.SetStatus = id, true
		changed = append(changed, "ステータス")
	}
	if len(add) > 0 || len(remove) > 0 {
		v, _, err := t.tasks.ReadAsAgent(ctx, r, r.TaskID)
		if err != nil {
			return nil, err
		}
		next := make([]task.Assignee, 0, len(v.Task.Assignees)+len(add))
		for _, a := range v.Task.Assignees {
			if !slices.Contains(remove, a) {
				next = append(next, a)
			}
		}
		for _, a := range add {
			if !slices.Contains(next, a) && !slices.Contains(remove, a) {
				next = append(next, a)
			}
		}
		patch.Assignees, patch.SetAssignees = next, true
		changed = append(changed, "担当者")
	}
	if len(changed) == 0 {
		return nil, toolInputError{msg: "変える項目がありません。title・body・status・addAssignees・removeAssignees のどれかを指定してください"}
	}
	if _, err := t.tasks.UpdateAsAgent(ctx, r, r.TaskID, patch); err != nil {
		return nil, err
	}
	return changed, nil
}

func parseAssignees(in []assigneeInput) ([]task.Assignee, error) {
	out := make([]task.Assignee, 0, len(in))
	for _, a := range in {
		kind, err := task.ParseAssigneeKind(a.Kind)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(a.ID)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid assignee id %q", domain.ErrValidation, a.ID)
		}
		out = append(out, task.Assignee{Kind: kind, ID: id})
	}
	return out, nil
}

// statusSet は run のワークスペースのステータスを、エージェントのスコープで読む。
func (t *Tools) statusSet(ctx context.Context, r agentrun.Run) (status.Set, error) {
	scope, err := t.scopes.AgentScope(ctx, r.WorkspaceID, r.AgentID)
	if err != nil {
		return status.Set{}, err
	}
	return t.statuses.LoadSet(ctx, scope)
}

// statusByName は名前の一致するステータスを返す。無ければ toolInputError(ErrNotFound にすると run を中止してしまう)。
func (t *Tools) statusByName(ctx context.Context, r agentrun.Run, name string) (status.ID, error) {
	set, err := t.statusSet(ctx, r)
	if err != nil {
		return status.ID{}, err
	}
	want := strings.TrimSpace(name)
	for _, s := range set.Statuses {
		if s.Name.String() == want {
			return s.ID, nil
		}
	}
	return status.ID{}, toolInputError{msg: fmt.Sprintf("ステータス %q はありません。read_task の statuses にある名前を指定してください", want)}
}

// mentionTargets は本文のメンションの相手を、人・エージェントとチームに分けて返す。
func mentionTargets(bodies ...string) ([]principal.Principal, []team.ID) {
	var ps []principal.Principal
	var ts []team.ID
	for _, b := range bodies {
		for _, m := range mention.Parse(b) {
			if m.Kind.IsTeam() {
				ts = append(ts, team.ID(m.ID))
			} else {
				ps = append(ps, principal.Principal{Kind: principal.Kind(m.Kind), ID: m.ID})
			}
		}
	}
	return ps, ts
}

// renderMentions は本文のメンション <@kind:id> を @表示名 にする。引けない相手は @(不明)。
func renderMentions(body string, people map[principal.Principal]string, teams map[team.ID]string) string {
	return mention.Replace(body, func(m mention.Mention) string {
		name, ok := "", false
		if m.Kind.IsTeam() {
			name, ok = teams[team.ID(m.ID)]
		} else {
			name, ok = people[principal.Principal{Kind: principal.Kind(m.Kind), ID: m.ID}]
		}
		if !ok {
			name = unknownName
		}
		return "@" + name
	})
}

// truncate は s を先頭 n 文字までにする。
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type apiAgentRun struct {
	ID          string `json:"id"`
	AgentID     string `json:"agentId"`
	RequesterID string `json:"requesterId"`
	Agent       *struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
	} `json:"agent"`
	Model     string  `json:"model"`
	Effort    string  `json:"effort"`
	Mode      string  `json:"mode"`
	State     string  `json:"state"`
	EndReason *string `json:"endReason"`
	CreatedAt string  `json:"createdAt"`
	EndedAt   *string `json:"endedAt"`
	Usage     struct {
		Input, CacheWrite, CacheRead, Output, Weighted int64
	} `json:"usage"`
	TokenLimit int64 `json:"tokenLimit"`
	Steps      []struct {
		At      string `json:"at"`
		Tool    string `json:"tool"`
		Summary string `json:"summary"`
		IsError bool   `json:"isError"`
	} `json:"steps"`
	Questions []struct {
		CommentID string   `json:"commentId"`
		Options   []string `json:"options"`
		Waiting   bool     `json:"waiting"`
		Proposal  *struct {
			Subtasks []struct {
				Title string `json:"title"`
				Body  string `json:"body"`
				After []int  `json:"after"`
			} `json:"subtasks"`
			ApprovedBy     *string  `json:"approvedBy"`
			CreatedTaskIDs []string `json:"createdTaskIds"`
		} `json:"proposal"`
	} `json:"questions"`
}

func agentRunsPath(ws workspace.ID, id task.ID) string { return taskPath(ws, id) + "/agent-runs" }

func cancelRunPath(ws workspace.ID, id agentrun.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/agent-runs/" + uuid.UUID(id).String() + "/cancel"
}

func approveProposalPath(ws workspace.ID, id agentrun.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/agent-runs/" + uuid.UUID(id).String() + "/approve-proposal"
}

func settingsPath(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/agent-settings"
}

// queueRun は owner の依頼で tk に run を立てる。
func (e taskEnv) queueRun(t *testing.T, tk task.Task) agentrun.ID {
	t.Helper()
	var id agentrun.ID
	err := e.tx.InTx(context.Background(), func(ctx context.Context) error {
		var err error
		requester := e.owner.ID
		id, _, err = e.runs.CreateOrAppend(ctx, agentrun.New(tk, e.coder, requester, agentrun.DefaultTokenLimit(), agentrun.Override{}), "直してください", requester, agentrun.SourceComment)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// 一覧は要約だけを返す。ツールの結果の中身・手の中身・キーは応答に含まれない。
func TestAgentRunAPI_List(t *testing.T) {
	e := newTaskEnv(t)
	id := e.queueRun(t, e.pubTask)
	const secret = "TOOL-OUTPUT-SECRET-BODY"
	err := e.runs.SaveToolResult(context.Background(), agentrun.ToolResult{
		RunID: id, StepSeq: 1, ToolUseID: "toolu_1", Tool: "read_task", Content: secret, Summary: "タスクを読んだ",
	})
	if err != nil {
		t.Fatal(err)
	}
	newer := e.queueRunAfterEnd(t, id)

	w := request(e.router, http.MethodGet, agentRunsPath(e.wsA, e.pubTask.ID), "viewer", "")
	mustStatus(t, w, http.StatusOK, "list")
	for _, banned := range []string{secret, `"content"`, `"input":{`, "sk-ant", "apiKey", "message"} {
		if strings.Contains(w.Body.String(), banned) {
			t.Errorf("response has %q: %s", banned, w.Body.String())
		}
	}
	runs := decodeJSON[[]apiAgentRun](t, w)
	if len(runs) != 2 || runs[0].ID != uuid.UUID(newer).String() || runs[1].ID != uuid.UUID(id).String() {
		t.Fatalf("runs = %+v", runs)
	}
	old := runs[1]
	if old.State != "canceled" || old.EndReason == nil || *old.EndReason != "canceled_by_user" || old.EndedAt == nil {
		t.Errorf("old = %+v", old)
	}
	if old.Agent == nil || old.Agent.Name != "coder" || old.Agent.DisplayName != "Coder" || old.AgentID != e.coder.ID.String() {
		t.Errorf("agent = %+v", old.Agent)
	}
	if len(old.Steps) != 1 || old.Steps[0].Summary != "タスクを読んだ" || old.Steps[0].Tool != "read_task" || old.Steps[0].At == "" {
		t.Errorf("steps = %+v", old.Steps)
	}
	if old.Model != "claude-opus-5-5" || old.Effort != "high" || old.Mode != "edit" {
		t.Errorf("model/effort/mode = %q/%q/%q", old.Model, old.Effort, old.Mode)
	}
	if old.TokenLimit != agentrun.DefaultTokenLimit().Int64() || runs[0].Steps == nil {
		t.Errorf("limit/steps = %d %v", old.TokenLimit, runs[0].Steps)
	}

	// 見えない(非公開プロジェクトの非参加者)・別のワークスペースのタスクは 404。
	for _, c := range []struct {
		who string
		ws  workspace.ID
		id  task.ID
	}{{"memberNP", e.wsA, e.privTask.ID}, {"adminNP", e.wsA, e.privTask.ID}, {"viewer", e.wsA, e.foreignTask.ID}} {
		if w := request(e.router, http.MethodGet, agentRunsPath(c.ws, c.id), c.who, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s, want 404", c.who, w.Code, w.Body.String())
		}
	}
}

// 質問は書いた順に返り、待っている質問だけ waiting になる。質問が無い run は null でなく空の配列、選択肢が無い質問も同じ。
func TestAgentRunAPI_Questions(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	id := e.queueRun(t, e.pubTask)
	other := e.queueRunAfterEnd(t, id)
	r, err := e.runs.Find(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = r.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	first := agentrun.Question{RunID: r.ID, AgentID: r.AgentID, CommentID: comment.NewID(), Options: []string{"はい", "いいえ"}}
	second := agentrun.Question{RunID: r.ID, AgentID: r.AgentID, CommentID: comment.NewID()}
	for _, q := range []agentrun.Question{first, second} {
		if err := e.runs.SaveQuestion(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	waiting, err := r.WaitForReply(agentrun.ReplyWait{StepSeq: 1, ToolUseID: "toolu_1", CommentID: second.CommentID, Since: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Save(ctx, waiting); err != nil {
		t.Fatal(err)
	}

	get := func() []apiAgentRun {
		w := request(e.router, http.MethodGet, agentRunsPath(e.wsA, e.pubTask.ID), "viewer", "")
		mustStatus(t, w, http.StatusOK, "list")
		if strings.Contains(w.Body.String(), `"options":null`) || strings.Contains(w.Body.String(), `"questions":null`) {
			t.Errorf("null in response: %s", w.Body.String())
		}
		return decodeJSON[[]apiAgentRun](t, w)
	}
	runs := get()
	if len(runs) != 2 || runs[1].Questions == nil || len(runs[1].Questions) != 0 {
		t.Fatalf("old run questions = %+v", runs[1].Questions)
	}
	qs := runs[0].Questions
	if runs[0].State != "waiting_reply" || len(qs) != 2 {
		t.Fatalf("state/questions = %s %+v", runs[0].State, qs)
	}
	if qs[0].CommentID != uuid.UUID(first.CommentID).String() || len(qs[0].Options) != 2 || qs[0].Options[0] != "はい" || qs[0].Waiting {
		t.Errorf("first = %+v", qs[0])
	}
	if qs[1].CommentID != uuid.UUID(second.CommentID).String() || qs[1].Options == nil || len(qs[1].Options) != 0 || !qs[1].Waiting {
		t.Errorf("second = %+v", qs[1])
	}

	resumed, err := waiting.ResumeFromReply(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Save(ctx, resumed); err != nil {
		t.Fatal(err)
	}
	for i, q := range get()[0].Questions {
		if q.Waiting {
			t.Errorf("after resume: question %d is waiting", i)
		}
	}
}

// queueRunAfterEnd は id の run を中止にしてから、同じタスクに新しい run を立てる。
func (e taskEnv) queueRunAfterEnd(t *testing.T, id agentrun.ID) agentrun.ID {
	t.Helper()
	if w := request(e.router, http.MethodPost, cancelRunPath(e.wsA, id), "owner", ""); w.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
	}
	return e.queueRun(t, e.pubTask)
}

func TestAgentRunAPI_Cancel(t *testing.T) {
	e := newTaskEnv(t)
	id := e.queueRun(t, e.pubTask)

	if w := request(e.router, http.MethodPost, cancelRunPath(e.wsA, id), "viewer", ""); w.Code != http.StatusForbidden {
		t.Errorf("viewer: %d %s, want 403", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, cancelRunPath(e.wsB, id), "adminB", ""); w.Code != http.StatusNotFound {
		t.Errorf("other workspace: %d %s, want 404", w.Code, w.Body.String())
	}
	w := request(e.router, http.MethodPost, cancelRunPath(e.wsA, id), "memberNP", "")
	mustStatus(t, w, http.StatusNoContent, "cancel")
	w = request(e.router, http.MethodPost, cancelRunPath(e.wsA, id), "memberNP", "")
	mustStatus(t, w, http.StatusConflict, "cancel again")

	// 非公開プロジェクトの run は、参加者でない人には 404(ワークスペース管理者も)。
	priv := e.queueRun(t, e.privTask)
	for _, who := range []string{"memberNP", "adminNP"} {
		if w := request(e.router, http.MethodPost, cancelRunPath(e.wsA, priv), who, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s, want 404", who, w.Code, w.Body.String())
		}
	}
	mustStatus(t, request(e.router, http.MethodPost, cancelRunPath(e.wsA, priv), "owner", ""), http.StatusNoContent, "owner cancels private")
}

// 待っている提案を承認すると 204 で、一覧の提案に承認した人とできた子タスクが載る。ただの質問は proposal を省く。
func TestAgentRunAPI_ApproveProposal(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	id := e.queueRun(t, e.pubTask)
	r, err := e.runs.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = r.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	subs, err := agentrun.NewProposedSubtasks([]agentrun.ProposedSubtaskInput{{Title: "API", Body: "API の本文"}, {Title: "画面", Body: "画面の本文", After: []int{1}}})
	if err != nil {
		t.Fatal(err)
	}
	question := agentrun.Question{RunID: r.ID, AgentID: r.AgentID, CommentID: comment.NewID()}
	proposal := agentrun.Question{RunID: r.ID, AgentID: r.AgentID, CommentID: comment.NewID(), Subtasks: subs}
	for _, q := range []agentrun.Question{question, proposal} {
		if err := e.runs.SaveQuestion(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if r, err = r.WaitForReply(agentrun.ReplyWait{StepSeq: 1, ToolUseID: "toolu_1", CommentID: proposal.CommentID, Since: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	get := func() apiAgentRun {
		w := request(e.router, http.MethodGet, agentRunsPath(e.wsA, e.pubTask.ID), "viewer", "")
		mustStatus(t, w, http.StatusOK, "list")
		for _, banned := range []string{`"proposal":null`, `"after":null`, `"createdTaskIds":null`, `"approvedBy":null`} {
			if strings.Contains(w.Body.String(), banned) {
				t.Errorf("response has %s: %s", banned, w.Body.String())
			}
		}
		runs := decodeJSON[[]apiAgentRun](t, w)
		if len(runs) != 1 || len(runs[0].Questions) != 2 {
			t.Fatalf("runs = %+v, want 1 with 2 questions", runs)
		}
		return runs[0]
	}

	qs := get().Questions
	if qs[0].Proposal != nil {
		t.Errorf("question has a proposal: %+v", qs[0].Proposal)
	}
	p := qs[1].Proposal
	if p == nil || len(p.Subtasks) != 2 || p.ApprovedBy != nil || p.CreatedTaskIDs == nil || len(p.CreatedTaskIDs) != 0 {
		t.Fatalf("proposal before the approval = %+v", p)
	}
	if x := p.Subtasks[0]; x.Title != "API" || x.Body != "API の本文" || x.After == nil || len(x.After) != 0 {
		t.Errorf("first subtask = %+v", x)
	}
	if x := p.Subtasks[1]; x.Title != "画面" || x.Body != "画面の本文" || len(x.After) != 1 || x.After[0] != 1 {
		t.Errorf("second subtask = %+v", x)
	}

	path := approveProposalPath(e.wsA, id)
	body := func(c comment.ID) string { return `{"commentId":"` + uuid.UUID(c).String() + `"}` }
	for _, bad := range []string{`{}`, ``, `{"commentId":"x"}`} {
		mustStatus(t, request(e.router, http.MethodPost, path, "memberNP", bad), http.StatusBadRequest, "body "+bad)
	}
	mustStatus(t, request(e.router, http.MethodPost, path, "viewer", body(proposal.CommentID)), http.StatusForbidden, "viewer")
	mustStatus(t, request(e.router, http.MethodPost, approveProposalPath(e.wsB, id), "adminB", body(proposal.CommentID)), http.StatusNotFound, "other workspace")
	mustStatus(t, request(e.router, http.MethodPost, path, "memberNP", body(question.CommentID)), http.StatusConflict, "plain question")
	mustStatus(t, request(e.router, http.MethodPost, path, "memberNP", body(proposal.CommentID)), http.StatusNoContent, "approve")
	mustStatus(t, request(e.router, http.MethodPost, path, "memberNP", body(proposal.CommentID)), http.StatusConflict, "approve again")

	run := get()
	p = run.Questions[1].Proposal
	if run.State != "completed" || p == nil || p.ApprovedBy == nil || *p.ApprovedBy != uuid.UUID(e.memberNP.ID).String() || len(p.CreatedTaskIDs) != 2 {
		t.Errorf("after the approval: state = %s, proposal = %+v", run.State, p)
	}
}

func TestAgentSettingsAPI(t *testing.T) {
	e := newTaskEnv(t)
	type settings struct {
		RunTokenLimit      int64 `json:"runTokenLimit"`
		MaxConcurrentRuns  int   `json:"maxConcurrentRuns"`
		MonthlyTokenBudget int64 `json:"monthlyTokenBudget"`
		MonthlyTokenUsage  int64 `json:"monthlyTokenUsage"`
		CanManage          bool  `json:"canManage"`
	}
	w := request(e.router, http.MethodGet, settingsPath(e.wsA), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "get as member")
	want := settings{RunTokenLimit: 2_000_000, MaxConcurrentRuns: 2, MonthlyTokenBudget: 20_000_000}
	if got := decodeJSON[settings](t, w); got != want {
		t.Errorf("member = %+v, want %+v", got, want)
	}
	w = request(e.router, http.MethodGet, settingsPath(e.wsA), "adminNP", "")
	mustStatus(t, w, http.StatusOK, "get as admin")
	if got := decodeJSON[settings](t, w); !got.CanManage {
		t.Errorf("admin = %+v", got)
	}

	valid := `{"runTokenLimit":500000,"maxConcurrentRuns":3,"monthlyTokenBudget":5000000}`
	if w := request(e.router, http.MethodPut, settingsPath(e.wsA), "memberNP", valid); w.Code != http.StatusForbidden {
		t.Errorf("member put: %d %s, want 403", w.Code, w.Body.String())
	}
	for _, body := range []string{
		`{"runTokenLimit":99999,"maxConcurrentRuns":2,"monthlyTokenBudget":5000000}`,
		`{"runTokenLimit":100000001,"maxConcurrentRuns":2,"monthlyTokenBudget":5000000}`,
		`{"runTokenLimit":"x","maxConcurrentRuns":2,"monthlyTokenBudget":5000000}`,
		`{"runTokenLimit":500000,"maxConcurrentRuns":0,"monthlyTokenBudget":5000000}`,
		`{"runTokenLimit":500000,"maxConcurrentRuns":5,"monthlyTokenBudget":5000000}`,
		`{"runTokenLimit":500000,"maxConcurrentRuns":2,"monthlyTokenBudget":999999}`,
		`{"runTokenLimit":500000,"maxConcurrentRuns":2,"monthlyTokenBudget":10000000001}`,
		`{"runTokenLimit":500000}`,
	} {
		if w := request(e.router, http.MethodPut, settingsPath(e.wsA), "adminNP", body); w.Code != http.StatusBadRequest {
			t.Errorf("put %s: %d %s, want 400", body, w.Code, w.Body.String())
		}
	}
	w = request(e.router, http.MethodPut, settingsPath(e.wsA), "adminNP", valid)
	mustStatus(t, w, http.StatusOK, "put")
	want = settings{RunTokenLimit: 500_000, MaxConcurrentRuns: 3, MonthlyTokenBudget: 5_000_000, CanManage: true}
	if got := decodeJSON[settings](t, w); got != want {
		t.Errorf("put = %+v, want %+v", got, want)
	}
	if err := e.runs.AddMonthlyUsage(context.Background(), e.wsA, agentrun.UsageMonth(time.Now()), agentrun.Usage{Output: 4_321}); err != nil {
		t.Fatal(err)
	}
	w = request(e.router, http.MethodGet, settingsPath(e.wsA), "viewer", "")
	want = settings{RunTokenLimit: 500_000, MaxConcurrentRuns: 3, MonthlyTokenBudget: 5_000_000, MonthlyTokenUsage: 4_321}
	if got := decodeJSON[settings](t, w); got != want {
		t.Errorf("viewer after = %+v, want %+v", got, want)
	}
	if w := request(e.router, http.MethodGet, settingsPath(e.wsB), "viewer", ""); w.Code != http.StatusNotFound {
		t.Errorf("non-member: %d, want 404", w.Code)
	}
}

// 使用量の集計はメンバーなら誰でも読める。見られないプロジェクトのタスクは名前を返さず、その他に入れる。予算は今月だけ返す。
func TestAgentUsageAPI(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	for tokens, tk := range map[int64]task.Task{300: e.pubTask, 4_000: e.privTask} {
		id := e.queueRun(t, tk)
		step := agentrun.Step{RunID: id, Seq: 1, Kind: agentrun.StepAssistant, Content: json.RawMessage(`{}`), Usage: agentrun.Usage{Input: tokens}}
		if err := e.runs.AppendStep(ctx, step); err != nil {
			t.Fatal(err)
		}
	}
	type spend struct {
		Tokens int64 `json:"tokens"`
		Runs   int   `json:"runs"`
	}
	type report struct {
		Month              string `json:"month"`
		MonthlyTokenBudget *int64 `json:"monthlyTokenBudget"`
		Total              spend  `json:"total"`
		Agents             []struct {
			Agent *struct {
				Name string `json:"name"`
			} `json:"agent"`
			Spend spend `json:"spend"`
		} `json:"agents"`
		Tasks []struct {
			TaskID string `json:"taskId"`
			Key    string `json:"key"`
			Title  string `json:"title"`
			Spend  spend  `json:"spend"`
		} `json:"tasks"`
		OtherTasks spend `json:"otherTasks"`
	}
	path := "/api/workspaces/" + uuid.UUID(e.wsA).String() + "/agent-usage"
	month := agentrun.UsageMonth(time.Now())

	w := request(e.router, http.MethodGet, path, "owner", "")
	mustStatus(t, w, http.StatusOK, "participant")
	r := decodeJSON[report](t, w)
	if len(r.Tasks) != 2 || r.Tasks[0].TaskID != uuid.UUID(e.privTask.ID).String() || r.Tasks[0].Title != e.privTask.Title.String() || r.OtherTasks != (spend{}) {
		t.Errorf("participant = %+v", r)
	}
	if r.Month != month.Format("2006-01") || r.MonthlyTokenBudget == nil || *r.MonthlyTokenBudget != 20_000_000 {
		t.Errorf("month/budget = %s %v", r.Month, r.MonthlyTokenBudget)
	}

	for _, who := range []string{"viewer", "adminNP"} {
		w = request(e.router, http.MethodGet, path+"?month="+month.Format("2006-01"), who, "")
		mustStatus(t, w, http.StatusOK, who)
		for _, banned := range []string{uuid.UUID(e.privTask.ID).String(), uuid.UUID(e.priv.ID).String(), e.privTask.Title.String(), e.priv.Key.String() + "-"} {
			if strings.Contains(w.Body.String(), banned) {
				t.Errorf("%s: response has %q: %s", who, banned, w.Body.String())
			}
		}
		r = decodeJSON[report](t, w)
		if len(r.Tasks) != 1 || r.Tasks[0].Spend != (spend{300, 1}) || r.OtherTasks != (spend{4_000, 1}) || r.Total != (spend{4_300, 2}) || r.MonthlyTokenBudget == nil {
			t.Errorf("%s = %+v", who, r)
		}
		if len(r.Agents) != 1 || r.Agents[0].Agent == nil || r.Agents[0].Agent.Name != "coder" || r.Agents[0].Spend != (spend{4_300, 2}) {
			t.Errorf("%s agents = %+v", who, r.Agents)
		}
	}

	w = request(e.router, http.MethodGet, path+"?month="+month.AddDate(0, -1, 0).Format("2006-01"), "viewer", "")
	mustStatus(t, w, http.StatusOK, "last month")
	if r = decodeJSON[report](t, w); r.Total != (spend{}) || r.Agents == nil || r.Tasks == nil || r.MonthlyTokenBudget != nil {
		t.Errorf("last month = %+v", r)
	}
	for _, bad := range []string{"2026-13", "x", ""} {
		mustStatus(t, request(e.router, http.MethodGet, path+"?month="+bad, "viewer", ""), http.StatusBadRequest, "month "+bad)
	}
	mustStatus(t, request(e.router, http.MethodGet, path, "adminB", ""), http.StatusNotFound, "non-member")
}

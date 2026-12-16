package httpapi

import (
	"context"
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
	} `json:"questions"`
}

func agentRunsPath(ws workspace.ID, id task.ID) string { return taskPath(ws, id) + "/agent-runs" }

func cancelRunPath(ws workspace.ID, id agentrun.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/agent-runs/" + uuid.UUID(id).String() + "/cancel"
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

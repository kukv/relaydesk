package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func reviewSettingsPath(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/agent-review-settings"
}

func reviewFlowsPath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/agent-review-flows"
}

func cancelReviewFlowPath(ws workspace.ID, id agentrun.ReviewFlowID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/agent-review-flows/" + id.String() + "/cancel"
}

type apiReviewSettings struct {
	ReviewerAgentID       string `json:"reviewerAgentId"`
	MaxLines              int    `json:"maxLines"`
	ReviewerAppRegistered bool   `json:"reviewerAppRegistered"`
	CanManage             bool   `json:"canManage"`
}

type apiReviewFlow struct {
	ID           string  `json:"id"`
	Phase        string  `json:"phase"`
	EndReason    *string `json:"endReason"`
	Round        int     `json:"round"`
	Manual       bool    `json:"manual"`
	RunID        *string `json:"runId"`
	PullRequests []struct {
		Repository string  `json:"repository"`
		Number     int     `json:"number"`
		URL        string  `json:"url"`
		MustFix    int     `json:"mustFix"`
		Optional   int     `json:"optional"`
		DropReason *string `json:"dropReason"`
		Lines      *int    `json:"lines"`
	} `json:"pullRequests"`
}

// seedReviewerApp はワークスペース ws にレビュー用の App の登録を足す。
func (e taskEnv) seedReviewerApp(t *testing.T, ws workspace.ID, by user.ID) {
	t.Helper()
	a := seedApp(t, e.gh, e.githubBox, ws, by)
	if err := e.gh.DeleteApp(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	reg, err := github.NewAppRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	a.Registration, a.Purpose, a.AppID, a.Slug, a.Name = reg, github.PurposeReviewer, 43, "your-reviewer", "your-reviewer"
	aad := uuid.UUID(reg)
	sealed, err := e.githubBox.Seal([]byte(`{"client_secret":"c","private_key":"k"}`), aad[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := e.gh.SaveApp(context.Background(), a, by, sealed); err != nil {
		t.Fatal(err)
	}
}

// 自動レビューの設定は、メンバーなら誰でも読め、変えられるのは管理者だけ。レビュー役は、同じワークスペースのエージェントで、
// レビュー用の App がある間だけ選べる。範囲外の上限は 400。agent-settings の PUT はレビューの設定を変えない。
func TestAgentReviewSettingsAPI(t *testing.T) {
	e := newTaskEnv(t)
	path := reviewSettingsPath(e.wsA)
	body := func(reviewer *agent.Agent, lines int) string {
		if reviewer == nil {
			return fmt.Sprintf(`{"maxLines":%d}`, lines)
		}
		return fmt.Sprintf(`{"reviewerAgentId":%q,"maxLines":%d}`, reviewer.ID.String(), lines)
	}

	w := request(e.router, http.MethodGet, path, "memberNP", "")
	mustStatus(t, w, http.StatusOK, "get as member")
	if got := decodeJSON[apiReviewSettings](t, w); got != (apiReviewSettings{MaxLines: 1000}) || strings.Contains(w.Body.String(), "reviewerAgentId") {
		t.Errorf("member = %s", w.Body.String())
	}
	w = request(e.router, http.MethodGet, path, "adminNP", "")
	if got := decodeJSON[apiReviewSettings](t, w); !got.CanManage {
		t.Errorf("admin = %+v", got)
	}
	if w := request(e.router, http.MethodGet, path, "adminB", ""); w.Code != http.StatusNotFound {
		t.Errorf("non-member get: %d, want 404", w.Code)
	}

	// メンバーの PUT は 403、メンバーでない人は 404。
	if w := request(e.router, http.MethodPut, path, "memberNP", body(&e.coder, 500)); w.Code != http.StatusForbidden {
		t.Errorf("member put: %d %s, want 403", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPut, path, "adminB", body(nil, 500)); w.Code != http.StatusNotFound {
		t.Errorf("non-member put: %d %s, want 404", w.Code, w.Body.String())
	}

	// レビュー用の App が無いのにレビュー役を選ぶと 400。「なし」にする・上限だけを変えるのはできる。
	if w := request(e.router, http.MethodPut, path, "adminNP", body(&e.coder, 500)); w.Code != http.StatusBadRequest {
		t.Errorf("no app: %d %s, want 400", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodPut, path, "adminNP", body(nil, 2_000))
	mustStatus(t, w, http.StatusOK, "lines only without app")
	if got := decodeJSON[apiReviewSettings](t, w); got != (apiReviewSettings{MaxLines: 2_000, CanManage: true}) {
		t.Errorf("lines only = %+v", got)
	}

	e.seedReviewerApp(t, e.wsA, e.owner.ID)
	for _, lines := range []string{"0", "-1", "100001"} {
		if w := request(e.router, http.MethodPut, path, "adminNP", fmt.Sprintf(`{"maxLines":%s}`, lines)); w.Code != http.StatusBadRequest {
			t.Errorf("maxLines %s: %d %s, want 400", lines, w.Code, w.Body.String())
		}
	}
	if w := request(e.router, http.MethodPut, path, "adminNP", `{"reviewerAgentId":"x","maxLines":5}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad agent id: %d %s, want 400", w.Code, w.Body.String())
	}
	// 別のワークスペースのエージェント・存在しないエージェントは 400(404 にしない)。
	foreign := agent.Agent{ID: agent.NewID(), WorkspaceID: e.wsB, Name: e.coder.Name, DisplayName: e.coder.DisplayName, Model: agent.DefaultModel}
	if err := db.NewAgentRepository(e.runs.DB).Create(context.Background(), foreign); err != nil {
		t.Fatal(err)
	}
	for _, a := range []agent.Agent{foreign, {ID: agent.NewID()}} {
		if w := request(e.router, http.MethodPut, path, "adminNP", body(&a, 500)); w.Code != http.StatusBadRequest {
			t.Errorf("agent %v: %d %s, want 400", a.ID, w.Code, w.Body.String())
		}
	}

	w = request(e.router, http.MethodPut, path, "adminNP", body(&e.coder, 100_000))
	mustStatus(t, w, http.StatusOK, "put reviewer")
	want := apiReviewSettings{ReviewerAgentID: e.coder.ID.String(), MaxLines: 100_000, ReviewerAppRegistered: true, CanManage: true}
	if got := decodeJSON[apiReviewSettings](t, w); got != want {
		t.Errorf("put = %+v, want %+v", got, want)
	}
	// 上限だけを変えるときも、レビュー役を選んだままなら App が要る(App がある間は通る)。
	mustStatus(t, request(e.router, http.MethodPut, path, "adminNP", body(&e.coder, 1)), http.StatusOK, "min lines")

	// agent-settings の PUT は、レビュー役と上限を変えない。
	mustStatus(t, request(e.router, http.MethodPut, settingsPath(e.wsA), "adminNP",
		`{"runTokenLimit":500000,"maxConcurrentRuns":3,"monthlyTokenBudget":5000000}`), http.StatusOK, "agent settings put")
	w = request(e.router, http.MethodGet, path, "viewer", "")
	mustStatus(t, w, http.StatusOK, "get as viewer")
	want.MaxLines, want.CanManage = 1, false
	if got := decodeJSON[apiReviewSettings](t, w); got != want {
		t.Errorf("after agent-settings put = %+v, want %+v", got, want)
	}

	// レビュー用の App が消えた後も、今のレビュー役のままなら上限だけを変えられる(別のエージェントへの変更は 400)。
	if err := e.gh.DeleteReviewerApp(context.Background(), e.wsA); err != nil {
		t.Fatal(err)
	}
	w = request(e.router, http.MethodPut, path, "adminNP", body(&e.coder, 7))
	mustStatus(t, w, http.StatusOK, "lines only after the app is gone")
	if got := decodeJSON[apiReviewSettings](t, w); got.ReviewerAgentID != e.coder.ID.String() || got.MaxLines != 7 || got.ReviewerAppRegistered {
		t.Errorf("lines only without app = %+v", got)
	}

	// レビュー役を省くと「なし」に戻る。
	w = request(e.router, http.MethodPut, path, "adminNP", body(nil, 300))
	mustStatus(t, w, http.StatusOK, "clear reviewer")
	if got := decodeJSON[apiReviewSettings](t, w); got.ReviewerAgentID != "" || strings.Contains(w.Body.String(), "reviewerAgentId") || got.MaxLines != 300 {
		t.Errorf("clear = %s", w.Body.String())
	}
}

// addFlow はタスク tk の流れ(段階 phase)を足す。PR は 2 つで、1 つは外れている。
func (e taskEnv) addFlow(t *testing.T, tk task.Task, phase agentrun.FlowPhase) agentrun.ReviewFlow {
	t.Helper()
	f := agentrun.ReviewFlow{
		ID: agentrun.NewReviewFlowID(), WorkspaceID: tk.WorkspaceID, TaskID: tk.ID, Trigger: agentrun.NewID(), Requester: e.owner.ID,
		Implementer: e.coder.ID, Reviewer: e.coder.ID, Phase: phase, Round: 1,
		PRs: []agentrun.FlowPR{
			{RepositoryID: 1, InstallationID: 9, FullName: "octo/app", Number: 7, Lines: 120, Must: 2, Optional: 1},
			{RepositoryID: 1, InstallationID: 9, FullName: "octo/app", Number: 6, Drop: agentrun.DropOnePerRepository},
		},
	}
	if err := e.runs.CreateFlow(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	return f
}

// 流れの一覧は、タスクを見られる人にだけ、新しい順に返す。外れた PR は dropReason を持ち、読んでいない行数は省く。
func TestAgentReviewFlowsAPI_List(t *testing.T) {
	e := newTaskEnv(t)
	first := e.addFlow(t, e.pubTask, agentrun.PhaseWaitingCI)
	second := e.addFlow(t, e.pubTask, agentrun.PhaseWaitingReview)
	e.addFlow(t, e.privTask, agentrun.PhaseWaitingCI)

	w := request(e.router, http.MethodGet, reviewFlowsPath(e.wsA, e.pubTask.ID), "viewer", "")
	mustStatus(t, w, http.StatusOK, "list")
	flows := decodeJSON[[]apiReviewFlow](t, w)
	if len(flows) != 2 || flows[0].ID != second.ID.String() || flows[1].ID != first.ID.String() {
		t.Fatalf("flows = %+v", flows)
	}
	f := flows[0]
	if f.Phase != "waiting_review" || f.Round != 1 || f.Manual || f.EndReason != nil || f.RunID != nil || len(f.PullRequests) != 2 {
		t.Errorf("flow = %+v", f)
	}
	live, dropped := f.PullRequests[0], f.PullRequests[1]
	if live.Repository != "octo/app" || live.Number != 7 || live.URL != "https://github.com/octo/app/pull/7" || live.MustFix != 2 || live.Optional != 1 ||
		live.DropReason != nil || live.Lines == nil || *live.Lines != 120 {
		t.Errorf("live PR = %+v", live)
	}
	if dropped.DropReason == nil || *dropped.DropReason != "one_per_repository" || dropped.Lines != nil {
		t.Errorf("dropped PR = %+v", dropped)
	}

	empty := request(e.router, http.MethodGet, reviewFlowsPath(e.wsA, e.foreignTask.ID), "adminNP", "")
	if empty.Code != http.StatusNotFound {
		t.Errorf("task of another workspace: %d %s, want 404", empty.Code, empty.Body.String())
	}
	for _, who := range []string{"memberNP", "adminNP"} {
		if w := request(e.router, http.MethodGet, reviewFlowsPath(e.wsA, e.privTask.ID), who, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s private: %d %s, want 404", who, w.Code, w.Body.String())
		}
	}
	// 流れの無い、見られるタスクは null でなく空の配列。
	w = request(e.router, http.MethodGet, reviewFlowsPath(e.wsA, e.pubTask.ID), "owner", "")
	mustStatus(t, w, http.StatusOK, "owner list")
	e2 := newTaskEnv(t)
	w = request(e2.router, http.MethodGet, reviewFlowsPath(e2.wsA, e2.pubTask.ID), "viewer", "")
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("empty list = %s, want []", w.Body.String())
	}
}

// 待っている流れは、タスクを書ける人がやめられる(204)。閲覧だけの人は 403、見られない・別のワークスペースの流れは 404、
// 待っていない流れは 409。やめた流れは canceled_by_user で終わる。
func TestAgentReviewFlowsAPI_Cancel(t *testing.T) {
	e := newTaskEnv(t)
	waiting := e.addFlow(t, e.pubTask, agentrun.PhaseWaitingFix)
	reviewing := e.addFlow(t, e.pubTask, agentrun.PhaseReviewing)
	hidden := e.addFlow(t, e.privTask, agentrun.PhaseWaitingCI)

	if w := request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsA, waiting.ID), "viewer", ""); w.Code != http.StatusForbidden {
		t.Errorf("viewer: %d %s, want 403", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsB, waiting.ID), "adminB", ""); w.Code != http.StatusNotFound {
		t.Errorf("other workspace: %d %s, want 404", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsA, agentrun.NewReviewFlowID()), "memberNP", ""); w.Code != http.StatusNotFound {
		t.Errorf("unknown: %d %s, want 404", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsA, reviewing.ID), "memberNP", ""); w.Code != http.StatusConflict {
		t.Errorf("reviewing: %d %s, want 409", w.Code, w.Body.String())
	}
	for _, who := range []string{"memberNP", "adminNP"} {
		if w := request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsA, hidden.ID), who, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s private: %d %s, want 404", who, w.Code, w.Body.String())
		}
	}

	mustStatus(t, request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsA, waiting.ID), "memberNP", ""), http.StatusNoContent, "cancel")
	mustStatus(t, request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsA, waiting.ID), "memberNP", ""), http.StatusConflict, "cancel again")
	flows := decodeJSON[[]apiReviewFlow](t, request(e.router, http.MethodGet, reviewFlowsPath(e.wsA, e.pubTask.ID), "viewer", ""))
	byID := map[string]apiReviewFlow{}
	for _, f := range flows {
		byID[f.ID] = f
	}
	if got := byID[waiting.ID.String()]; got.Phase != "ended" || got.EndReason == nil || *got.EndReason != "canceled_by_user" {
		t.Errorf("canceled flow = %+v", got)
	}
	if got := byID[reviewing.ID.String()]; got.Phase != "reviewing" {
		t.Errorf("reviewing flow = %+v", got)
	}
	mustStatus(t, request(e.router, http.MethodPost, cancelReviewFlowPath(e.wsA, hidden.ID), "owner", ""), http.StatusNoContent, "owner cancels private")
}

// run の origin は最初の依頼の出どころで決まり(人のメンション・人が頼んだレビューは mention、サーバーが頼んだレビューは
// auto_review、指摘を直す依頼は review_findings、自動化の依頼は automation)、review はレビューを書いた run だけが持つ。
func TestAgentRunAPI_ReviewOrigin(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	mention := e.queueRun(t, e.pubTask)
	reviewer := agent.Agent{ID: agent.NewID(), WorkspaceID: e.wsA, Name: e.coder.Name, DisplayName: e.coder.DisplayName, Model: agent.DefaultModel}
	reviewer.Name, _ = agent.NewName("reviewer")
	if err := db.NewAgentRepository(e.runs.DB).Create(ctx, reviewer); err != nil {
		t.Fatal(err)
	}
	flow := e.addFlow(t, e.pubTask, agentrun.PhaseWaitingReview)
	create := func(a agent.Agent, mode agentrun.Mode, src agentrun.Source) agentrun.ID {
		r := agentrun.New(e.pubTask, a, e.owner.ID, agentrun.DefaultTokenLimit(), agentrun.Override{Mode: mode})
		r.Flow = flow.ID
		err := e.tx.InTx(ctx, func(ctx context.Context) error {
			ok, err := e.runs.CreateRun(ctx, r, "お願いします", e.owner.ID, src)
			if err == nil && !ok {
				err = fmt.Errorf("run not created")
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	// 同じタスク・同じエージェントの終わっていない run は 1 つだけなので、mention の run を先に終える。
	mustStatus(t, request(e.router, http.MethodPost, cancelRunPath(e.wsA, mention), "owner", ""), http.StatusNoContent, "cancel")
	auto := create(reviewer, agentrun.ModeReview, agentrun.SourceReviewRequest)
	if err := e.runs.SaveRunReview(ctx, agentrun.RunReview{
		RunID: auto, RepositoryID: 1, FullName: "octo/app", Number: 7, SHA: "s", GitHubReviewID: 1, Summary: "x",
		Findings: []agentrun.Finding{
			{Path: "a.go", Line: 1, Body: "b", Severity: agentrun.SeverityMust},
			{Path: "a.go", Line: 2, Body: "b", Severity: agentrun.SeverityOptional},
			{Path: "a.go", Line: 3, Body: "b", Severity: agentrun.SeverityOptional},
		},
	}); err != nil {
		t.Fatal(err)
	}
	fix := create(e.coder, agentrun.ModeEdit, agentrun.SourceReviewFindings)
	fixer := agent.Agent{ID: agent.NewID(), WorkspaceID: e.wsA, DisplayName: e.coder.DisplayName, Model: agent.DefaultModel}
	fixer.Name, _ = agent.NewName("fixer")
	if err := db.NewAgentRepository(e.runs.DB).Create(ctx, fixer); err != nil {
		t.Fatal(err)
	}
	automated := agentrun.NewAutomated(e.pubTask, fixer, e.owner.ID, agentrun.DefaultTokenLimit())
	if ok, err := e.runs.CreateRun(ctx, automated, "直してください", e.owner.ID, agentrun.SourceAutomation); err != nil || !ok {
		t.Fatalf("create automated run = %v, %v", ok, err)
	}

	w := request(e.router, http.MethodGet, agentRunsPath(e.wsA, e.pubTask.ID), "viewer", "")
	mustStatus(t, w, http.StatusOK, "list")
	type run struct {
		ID     string `json:"id"`
		Mode   string `json:"mode"`
		Origin string `json:"origin"`
		Review *struct {
			MustFix  int `json:"mustFix"`
			Optional int `json:"optional"`
		} `json:"review"`
	}
	got := map[string]run{}
	for _, r := range decodeJSON[[]run](t, w) {
		got[r.ID] = r
	}
	if len(got) != 4 {
		t.Fatalf("runs = %+v", got)
	}
	if r := got[uuid.UUID(mention).String()]; r.Origin != "mention" || r.Review != nil {
		t.Errorf("mention run = %+v", r)
	}
	if r := got[uuid.UUID(auto).String()]; r.Origin != "auto_review" || r.Mode != "review" || r.Review == nil || r.Review.MustFix != 1 || r.Review.Optional != 2 {
		t.Errorf("auto review run = %+v", r)
	}
	if r := got[uuid.UUID(fix).String()]; r.Origin != "review_findings" || r.Review != nil {
		t.Errorf("findings run = %+v", r)
	}
	if r := got[uuid.UUID(automated.ID).String()]; r.Origin != "automation" || r.Review != nil {
		t.Errorf("automated run = %+v", r)
	}
}

// domain の値はすべて API の enum にある値で返す(足し忘れると、画面が受け取れない値を返す)。値を足したら、ここにも足す。
// 流れの終わりの requester_lost_access と task_moved は API の enum に無く、run_ended で返す。run の終わりの task_moved も無く、
// task_unavailable で返す。
func TestAgentReviewEnumsCoverDomain(t *testing.T) {
	for _, v := range []string{"waiting_ci", "waiting_review", "reviewing", "waiting_fix", "fixing", "ended"} {
		if p, err := agentrun.ParseFlowPhase(v); err != nil || !api.AgentReviewFlowPhase(p).Valid() {
			t.Errorf("flow phase %q: parse %v, api valid = %v", v, err, api.AgentReviewFlowPhase(p).Valid())
		}
	}
	for _, v := range []string{
		"clean", "findings_left", "not_fixed", "no_review", "no_auto_fix", "no_pull_request", "agent_gone", "run_ended",
		"requester_lost_access", "canceled_by_user", "superseded", "task_gone", "task_moved",
	} {
		e, err := agentrun.ParseFlowEnd(v)
		if err != nil {
			t.Errorf("flow end %q: parse %v", v, err)
			continue
		}
		want := api.AgentReviewFlowEnd(v)
		if e.IsRequesterLostAccess() || e.IsTaskMoved() {
			want = api.AgentReviewFlowEndRunEnded
		}
		got := toAPIAgentReviewFlow(agentrun.ReviewFlow{Phase: agentrun.PhaseEnded, End: e}).EndReason
		if got == nil || *got != want || !got.Valid() {
			t.Errorf("flow end %q: api = %v, want %q in the enum", v, got, want)
		}
	}
	for _, v := range []string{
		"too_large", "ci_failed", "ci_timeout", "not_linked", "no_app", "closed", "clean", "not_fixed", "one_per_repository", "not_reviewed",
	} {
		if d, err := agentrun.ParseFlowDrop(v); err != nil || !api.AgentReviewFlowDrop(d).Valid() {
			t.Errorf("flow drop %q: parse %v, api valid = %v", v, err, api.AgentReviewFlowDrop(d).Valid())
		}
	}
	for _, v := range []string{
		"completed", "token_limit", "time_limit", "auth_failed", "api_key_invalid", "api_key_missing", "refusal", "max_tokens",
		"provider_error", "requester_lost_access", "canceled_by_user", "agent_deleted", "task_unavailable", "budget_exhausted",
		"sandbox_lost", "internal_error", "blocked", "review_unavailable", "task_moved",
	} {
		r, err := agentrun.ParseEndReason(v)
		if err != nil {
			t.Errorf("end reason %q: parse %v", v, err)
			continue
		}
		want := api.AgentRunEndReason(v)
		if r.IsTaskMoved() {
			want = api.AgentRunEndReasonTaskUnavailable
		}
		got := toAPIAgentRun(appagentrun.RunRecord{Run: agentrun.Run{EndReason: r}}, nil).EndReason
		if got == nil || *got != want || !got.Valid() {
			t.Errorf("end reason %q: api = %v, want %q in the enum", v, got, want)
		}
	}
	for _, v := range []string{"edit", "explore", "review"} {
		if m, err := agentrun.ParseMode(v); err != nil || !api.AgentRunMode(m).Valid() {
			t.Errorf("mode %q: parse %v, api valid = %v", v, err, api.AgentRunMode(m).Valid())
		}
	}
	for _, o := range []agentrun.Origin{agentrun.OriginMention, agentrun.OriginAutoReview, agentrun.OriginReviewFindings, agentrun.OriginAutomation} {
		if !api.AgentRunOrigin(o).Valid() {
			t.Errorf("origin %q is not in the API", o)
		}
	}
}

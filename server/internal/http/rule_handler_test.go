package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type apiRule struct {
	ID        string   `json:"id"`
	ProjectID *string  `json:"projectId"`
	Name      string   `json:"name"`
	Enabled   bool     `json:"enabled"`
	Problems  []string `json:"problems"`
	CanEdit   bool     `json:"canEdit"`
}

type apiRuleRun struct {
	ID      string `json:"id"`
	TaskID  string `json:"taskId"`
	TaskKey string `json:"taskKey"`
}

// doneRuleBody は「作られたら完了にする」ルールの本文(カタログの個別の値を使わない)。
const doneRuleBody = `{"name":"完了にする","trigger":{"kind":"task_created"},"actions":[{"kind":"set_status","target":"self","status":{"category":"done"}}]}`

func workspaceRulesPath(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/rules"
}

func projectRulesPath(ws workspace.ID, p project.ID) string {
	return projectPath(ws, p) + "/rules"
}

func rulePath(ws workspace.ID, id string) string {
	return workspaceRulesPath(ws) + "/" + id
}

func decodeRule(t *testing.T, w *httptest.ResponseRecorder, want int, what string) apiRule {
	t.Helper()
	mustStatus(t, w, want, what)
	var r apiRule
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatalf("%s: body %q: %v", what, w.Body.String(), err)
	}
	return r
}

func decodeRules(t *testing.T, w *httptest.ResponseRecorder, what string) []apiRule {
	t.Helper()
	mustStatus(t, w, http.StatusOK, what)
	var rs []apiRule
	if err := json.Unmarshal(w.Body.Bytes(), &rs); err != nil {
		t.Fatalf("%s: body %q: %v", what, w.Body.String(), err)
	}
	return rs
}

func (e taskEnv) runKeys(t *testing.T, ruleID, token string) []string {
	t.Helper()
	w := request(e.router, http.MethodGet, rulePath(e.wsA, ruleID)+"/runs", token, "")
	mustStatus(t, w, http.StatusOK, "runs as "+token)
	var runs []apiRuleRun
	if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, r := range runs {
		keys = append(keys, r.TaskKey)
	}
	return keys
}

func (e taskEnv) appendRun(t *testing.T, ruleID string, ws workspace.ID, tk task.Task) {
	t.Helper()
	id, err := rule.ParseID(ruleID)
	if err != nil {
		t.Fatal(err)
	}
	r := rule.Rule{ID: id, WorkspaceID: ws}
	run := rule.NewRun(r, occurrence.Occurrence{ID: occurrence.NewID(), TaskID: tk.ID}, rule.OutcomeApplied, "", time.Now())
	if err := e.ruleRepo.AppendRun(context.Background(), run); err != nil {
		t.Fatal(err)
	}
}

// 新しいワークスペースには既定のルール 3・1・2 の 3 件が入り、メンバーは読めるが変えられない。
func TestRuleAPI_DefaultRuleSeeded(t *testing.T) {
	e := newTaskEnv(t)
	rs := decodeRules(t, request(e.router, http.MethodGet, workspaceRulesPath(e.wsA), "memberNP", ""), "list")
	names := []string{"親タスクがキャンセルされたら子タスクもキャンセルにする", "PR が作られたらレビュー待ちにする", "PR がすべてマージされたら完了にする"}
	if len(rs) != len(names) {
		t.Fatalf("rules = %+v", rs)
	}
	for i, r := range rs {
		if r.Name != names[i] || !r.Enabled || r.CanEdit || r.ProjectID != nil || len(r.Problems) != 0 {
			t.Errorf("rule %d = %+v", i, r)
		}
	}
	if rs := decodeRules(t, request(e.router, http.MethodGet, workspaceRulesPath(e.wsA), "adminNP", ""), "admin list"); !rs[0].CanEdit {
		t.Errorf("admin cannot edit the default rule: %+v", rs)
	}
}

// 非公開プロジェクトの参加者でないメンバー(ワークスペース管理者を含む)には、そのプロジェクトのルールの一覧・作成・
// 並べ替えと、ID での取得・更新・削除・記録が、存在しないプロジェクト・ルールと同じ 404 になる。ワークスペースのルールの
// 記録には、そのプロジェクトのタスクが出ない。何も変わらない。
func TestRuleAPI_PrivateProjectLeak(t *testing.T) {
	e := newTaskEnv(t)
	priv := decodeRule(t, request(e.router, http.MethodPost, projectRulesPath(e.wsA, e.priv.ID), "owner", doneRuleBody), http.StatusCreated, "create")
	wsRule := decodeRules(t, request(e.router, http.MethodGet, workspaceRulesPath(e.wsA), "owner", ""), "list")[0]
	e.appendRun(t, wsRule.ID, e.wsA, e.privTask)
	e.appendRun(t, wsRule.ID, e.wsA, e.pubTask)
	e.appendRun(t, priv.ID, e.wsA, e.privTask)

	requests := func(p project.ID, id string) []projectReq {
		return []projectReq{
			{http.MethodGet, projectRulesPath(e.wsA, p), ""},
			{http.MethodPost, projectRulesPath(e.wsA, p), doneRuleBody},
			{http.MethodPut, projectRulesPath(e.wsA, p) + "/order", `{"ids":[]}`},
			{http.MethodGet, rulePath(e.wsA, id), ""},
			{http.MethodPatch, rulePath(e.wsA, id), `{"enabled":false}`},
			{http.MethodPatch, rulePath(e.wsA, id), `{"name":"x","enabled":true,"trigger":{"kind":"task_created"},"conditions":[],"actions":[{"kind":"set_status","target":"self","status":{"category":"done"}}]}`},
			{http.MethodDelete, rulePath(e.wsA, id), ""},
			{http.MethodGet, rulePath(e.wsA, id) + "/runs", ""},
		}
	}
	hidden := requests(e.priv.ID, priv.ID)
	unknown := requests(project.NewID(), uuid.NewString())
	for _, token := range []string{"adminNP", "memberNP"} {
		for i, r := range hidden {
			w := request(e.router, r.method, r.path, token, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404", token, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			wu := request(e.router, u.method, u.path, token, u.body)
			if wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s %s: hidden %d %s vs unknown %d %s", token, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
		if got := e.runKeys(t, wsRule.ID, token); len(got) != 1 || got[0] != "PUB-1" {
			t.Errorf("%s: workspace rule runs = %v, want only PUB-1", token, got)
		}
	}
	if got := e.runKeys(t, wsRule.ID, "owner"); len(got) != 2 || got[0] != "PUB-1" || got[1] != "PRIV-1" {
		t.Errorf("owner: workspace rule runs = %v", got)
	}
	got := decodeRule(t, request(e.router, http.MethodGet, rulePath(e.wsA, priv.ID), "owner", ""), http.StatusOK, "owner get")
	if !got.Enabled || got.Name != "完了にする" || !got.CanEdit {
		t.Errorf("private rule after = %+v", got)
	}
	if keys := e.runKeys(t, priv.ID, "owner"); len(keys) != 1 || keys[0] != "PRIV-1" {
		t.Errorf("private rule runs = %v", keys)
	}
}

// 別のワークスペースのルール・プロジェクトは、そのワークスペースのメンバーでも、パスのワークスペースが違えば 404。
// メンバーでないワークスペースのパスも、存在しないワークスペースと同じ 404。
func TestRuleAPI_OtherWorkspace404(t *testing.T) {
	e := newTaskEnv(t)
	aRule := decodeRules(t, request(e.router, http.MethodGet, workspaceRulesPath(e.wsA), "owner", ""), "list A")[0]
	bRule := decodeRules(t, request(e.router, http.MethodGet, workspaceRulesPath(e.wsB), "adminB", ""), "list B")[0]
	// memberNP は A と B の両方のメンバー。A のルール ID を B のパスで引くと、存在しない ID と同じ 404。
	for _, r := range []projectReq{
		{http.MethodGet, rulePath(e.wsB, aRule.ID), ""},
		{http.MethodPatch, rulePath(e.wsB, aRule.ID), `{"enabled":false}`},
		{http.MethodDelete, rulePath(e.wsB, aRule.ID), ""},
		{http.MethodGet, rulePath(e.wsB, aRule.ID) + "/runs", ""},
		{http.MethodGet, projectRulesPath(e.wsB, e.pub.ID), ""},
		{http.MethodPost, projectRulesPath(e.wsB, e.pub.ID), doneRuleBody},
	} {
		w := request(e.router, r.method, r.path, "memberNP", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404", r.method, r.path, w.Code, w.Body.String())
		}
	}
	// owner は B のメンバーでない。B の経路はすべて、存在しないワークスペースと同じ 404。
	for _, ws := range []workspace.ID{e.wsB, workspace.NewID()} {
		for _, r := range []projectReq{
			{http.MethodGet, workspaceRulesPath(ws), ""},
			{http.MethodPost, workspaceRulesPath(ws), doneRuleBody},
			{http.MethodPut, workspaceRulesPath(ws) + "/order", `{"ids":[]}`},
			{http.MethodGet, rulePath(ws, bRule.ID), ""},
		} {
			w := request(e.router, r.method, r.path, "owner", r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s: got %d %s, want 404", r.method, r.path, w.Code, w.Body.String())
			}
		}
	}
	if got := decodeRule(t, request(e.router, http.MethodGet, rulePath(e.wsA, aRule.ID), "owner", ""), http.StatusOK, "get A"); !got.Enabled {
		t.Errorf("A rule after = %+v", got)
	}
}

// 本文で参照するものが使えない・形が崩れている本文は 400(validation)。重複扱いのステータスへの set_status、別の
// ワークスペースのラベル・ステータス、分類と個別のステータスの両方の指定、PATCH の一部だけの本文、範囲外の limit。
func TestRuleAPI_ValidationIs400(t *testing.T) {
	e := newTaskEnv(t)
	dup := e.duplicateStatus(t)
	withAction := func(action string) string {
		return `{"name":"x","trigger":{"kind":"task_created"},"actions":[` + action + `]}`
	}
	bodies := map[string]string{
		"duplicate status": withAction(`{"kind":"set_status","target":"self","status":{"statusId":"` + dup + `"}}`),
		"foreign label":    withAction(`{"kind":"add_label","target":"self","labelId":"` + uuid.UUID(e.foreignLabel).String() + `"}`),
		"foreign status":   withAction(`{"kind":"set_status","target":"self","status":{"statusId":"` + e.foreignStatus.String() + `"}}`),
		"foreign team":     withAction(`{"kind":"add_assignee","target":"self","assignee":{"kind":"team","id":"` + uuid.UUID(e.foreignTeam).String() + `"}}`),
		"both refs":        withAction(`{"kind":"set_status","target":"self","status":{"category":"done","statusId":"` + dup + `"}}`),
		"unknown kind":     withAction(`{"kind":"explode","target":"self"}`),
		"no actions":       `{"name":"x","trigger":{"kind":"task_created"},"actions":[]}`,
		"blank name":       `{"name":"  ","trigger":{"kind":"task_created"},"actions":[{"kind":"set_status","target":"self","status":{"category":"done"}}]}`,
		"review on task_created": `{"name":"x","trigger":{"kind":"task_created","review":"approved"},` +
			`"actions":[{"kind":"set_status","target":"self","status":{"category":"done"}}]}`,
	}
	for name, body := range bodies {
		w := request(e.router, http.MethodPost, workspaceRulesPath(e.wsA), "adminNP", body)
		if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
			t.Errorf("%s: got %d %s, want 400 validation", name, w.Code, w.Body.String())
		}
	}
	created := decodeRule(t, request(e.router, http.MethodPost, workspaceRulesPath(e.wsA), "adminNP", doneRuleBody), http.StatusCreated, "create")
	for name, r := range map[string]projectReq{
		"partial patch": {http.MethodPatch, rulePath(e.wsA, created.ID), `{"name":"y","enabled":true}`},
		"empty patch":   {http.MethodPatch, rulePath(e.wsA, created.ID), `{}`},
		"limit 0":       {http.MethodGet, rulePath(e.wsA, created.ID) + "/runs?limit=0", ""},
		"limit 101":     {http.MethodGet, rulePath(e.wsA, created.ID) + "/runs?limit=101", ""},
	} {
		w := request(e.router, r.method, r.path, "adminNP", r.body)
		if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
			t.Errorf("%s: got %d %s, want 400 validation", name, w.Code, w.Body.String())
		}
	}
	// 権限の無いメンバーには、本文が正しくても 403。
	if w := request(e.router, http.MethodPost, workspaceRulesPath(e.wsA), "memberNP", doneRuleBody); w.Code != http.StatusForbidden {
		t.Errorf("member create: got %d %s, want 403", w.Code, w.Body.String())
	}
}

// PR のトリガー(レビューの結果つき)と条件 all_pull_requests_merged のルールを作って読める。条件の op は捨てる。
func TestRuleAPI_PullRequestTrigger(t *testing.T) {
	e := newTaskEnv(t)
	body := `{"name":"承認されたら完了","trigger":{"kind":"pull_request_reviewed","review":"approved"},` +
		`"conditions":[{"kind":"all_pull_requests_merged","op":"eq"}],` +
		`"actions":[{"kind":"set_status","target":"self","status":{"category":"done"}}]}`
	created := decodeRule(t, request(e.router, http.MethodPost, workspaceRulesPath(e.wsA), "adminNP", body), http.StatusCreated, "create")
	w := request(e.router, http.MethodGet, rulePath(e.wsA, created.ID), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "get")
	var got struct {
		Trigger    map[string]any   `json:"trigger"`
		Conditions []map[string]any `json:"conditions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Trigger["kind"] != "pull_request_reviewed" || got.Trigger["review"] != "approved" {
		t.Errorf("trigger = %v", got.Trigger)
	}
	if len(got.Conditions) != 1 || got.Conditions[0]["kind"] != "all_pull_requests_merged" || got.Conditions[0]["op"] != nil {
		t.Errorf("conditions = %v", got.Conditions)
	}
}

// ラベルを消すとそれを使うルールは壊れ(missing_label)、有効・無効だけは PATCH で変えられる。
func TestRuleAPI_BrokenRuleCanBeDisabled(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/labels", "adminNP", `{"name":"bug","color":"#123456"}`)
	mustStatus(t, w, http.StatusCreated, "create label")
	var l struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"ラベル","trigger":{"kind":"task_created"},"conditions":[{"kind":"is_subtask","op":"garbage","subtask":true}],"actions":[{"kind":"add_label","target":"self","labelId":"` + l.ID + `"}]}`
	created := decodeRule(t, request(e.router, http.MethodPost, workspaceRulesPath(e.wsA), "adminNP", body), http.StatusCreated, "create rule")
	mustStatus(t, request(e.router, http.MethodDelete, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/labels/"+l.ID, "adminNP", ""), http.StatusNoContent, "delete label")

	got := decodeRule(t, request(e.router, http.MethodGet, rulePath(e.wsA, created.ID), "memberNP", ""), http.StatusOK, "get")
	if len(got.Problems) != 1 || got.Problems[0] != "missing_label" {
		t.Errorf("problems = %v, want [missing_label]", got.Problems)
	}
	off := decodeRule(t, request(e.router, http.MethodPatch, rulePath(e.wsA, created.ID), "adminNP", `{"enabled":false}`), http.StatusOK, "disable")
	if off.Enabled || len(off.Problems) != 1 {
		t.Errorf("disabled = %+v", off)
	}
	full := `{"name":"ラベル","enabled":true,"trigger":{"kind":"task_created"},"conditions":[],"actions":[{"kind":"add_label","target":"self","labelId":"` + l.ID + `"}]}`
	if w := request(e.router, http.MethodPatch, rulePath(e.wsA, created.ID), "adminNP", full); w.Code != http.StatusBadRequest {
		t.Errorf("full patch keeping the missing label: got %d %s, want 400", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPatch, rulePath(e.wsA, created.ID), "memberNP", `{"enabled":true}`); w.Code != http.StatusForbidden {
		t.Errorf("member enable: got %d %s, want 403", w.Code, w.Body.String())
	}
}

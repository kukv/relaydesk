package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type apiSearchResult struct {
	Tasks []struct {
		ID    string `json:"id"`
		Key   string `json:"key"`
		Title string `json:"title"`
	} `json:"tasks"`
	Comments []struct {
		ID      string `json:"id"`
		TaskID  string `json:"taskId"`
		TaskKey string `json:"taskKey"`
		Excerpt string `json:"excerpt"`
	} `json:"comments"`
}

func searchPath(ws workspace.ID, q string) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/search?q=" + url.QueryEscape(q)
}

func decodeSearch(t *testing.T, w *httptest.ResponseRecorder) apiSearchResult {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("search: %d %s", w.Code, w.Body.String())
	}
	var v apiSearchResult
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

func (r apiSearchResult) taskIDs() []string {
	out := []string{}
	for _, t := range r.Tasks {
		out = append(out, t.ID)
	}
	return out
}

// 非公開プロジェクトのタスクとコメントは、参加者でないメンバーにもワークスペース管理者にも検索結果に出ない。
// 参加者(オーナー)には出る。
func TestSearchAPI_PrivateProjectHidden(t *testing.T) {
	e := newTaskEnv(t)
	postComment(t, e.router, e.wsA, e.pubTask.ID, "owner", `{"body":"ひみつ 公開側のコメント"}`)
	postComment(t, e.router, e.wsA, e.privTask.ID, "owner", `{"body":"ひみつ 非公開側のコメント"}`)
	for _, id := range []string{e.pubTask.ID.String(), e.privTask.ID.String()} {
		w := request(e.router, http.MethodPatch, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/tasks/"+id, "owner", `{"title":"ひみつのタスク"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("rename: %d %s", w.Code, w.Body.String())
		}
	}

	owner := decodeSearch(t, request(e.router, http.MethodGet, searchPath(e.wsA, "ひみつ"), "owner", ""))
	if len(owner.Tasks) != 2 || len(owner.Comments) != 2 {
		t.Errorf("owner: %d tasks, %d comments, want 2 and 2", len(owner.Tasks), len(owner.Comments))
	}
	for _, token := range []string{"memberNP", "adminNP"} {
		got := decodeSearch(t, request(e.router, http.MethodGet, searchPath(e.wsA, "ひみつ"), token, ""))
		if len(got.Tasks) != 1 || got.Tasks[0].ID != e.pubTask.ID.String() {
			t.Errorf("%s tasks = %v, want only the public task", token, got.taskIDs())
		}
		if len(got.Comments) != 1 || got.Comments[0].TaskID != e.pubTask.ID.String() {
			t.Errorf("%s comments = %+v, want only the public one", token, got.Comments)
		}
	}
}

// 公開プロジェクトのタスクを非公開プロジェクトへ移すと、参加者でない人には、自分が書いたコメントも含めて
// タスクもコメントも検索に出なくなる。
func TestSearchAPI_HiddenAfterMoveToPrivate(t *testing.T) {
	e := newTaskEnv(t)
	postComment(t, e.router, e.wsA, e.pubTask.ID, "memberNP", `{"body":"移動前のメモ"}`)
	before := decodeSearch(t, request(e.router, http.MethodGet, searchPath(e.wsA, "公開のタスク"), "memberNP", ""))
	if len(before.Tasks) != 1 {
		t.Fatalf("before the move: %v", before.taskIDs())
	}
	w := request(e.router, http.MethodPost, taskPath(e.wsA, e.pubTask.ID)+"/move", "owner", `{"projectId":"`+e.priv.ID.String()+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}

	for _, q := range []string{"公開のタスク", "移動前のメモ"} {
		got := decodeSearch(t, request(e.router, http.MethodGet, searchPath(e.wsA, q), "memberNP", ""))
		if len(got.Tasks) != 0 || len(got.Comments) != 0 {
			t.Errorf("%q after the move: %+v", q, got)
		}
	}
	got := decodeSearch(t, request(e.router, http.MethodGet, searchPath(e.wsA, "移動前のメモ"), "owner", ""))
	if len(got.Comments) != 1 || got.Comments[0].TaskKey != "PRIV-2" {
		t.Errorf("owner after the move: %+v", got.Comments)
	}
}

// ワークスペースのメンバーでない人は 404。
func TestSearchAPI_NonMemberIs404(t *testing.T) {
	e := newTaskEnv(t)
	if w := request(e.router, http.MethodGet, searchPath(e.wsB, "x"), "owner", ""); w.Code != http.StatusNotFound {
		t.Errorf("got %d %s, want 404", w.Code, w.Body.String())
	}
}

// キーワードが空・空白だけ・101 文字・無いときは 400。
func TestSearchAPI_EmptyQueryIs400(t *testing.T) {
	e := newTaskEnv(t)
	long := make([]rune, 101)
	for i := range long {
		long[i] = 'a'
	}
	for name, path := range map[string]string{
		"empty":      searchPath(e.wsA, ""),
		"whitespace": searchPath(e.wsA, "  \u3000 "),
		"too long":   searchPath(e.wsA, string(long)),
		"missing":    "/api/workspaces/" + uuid.UUID(e.wsA).String() + "/search",
	} {
		if w := request(e.router, http.MethodGet, path, "owner", ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, w.Code, w.Body.String())
		}
	}
}

package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

type apiWorkRepository struct {
	ID           string `json:"id"`
	FullName     string `json:"fullName"`
	Description  string `json:"description"`
	SandboxImage string `json:"sandboxImage"`
}

func workReposPath(e githubEnv, p project.ID) string {
	return projectPath(e.wsA, p) + "/work-repositories"
}

// bindRepositories はワークスペース A に App を置き、GitHub の API がインストール 8 の your-org/api(ID 21)と
// your-org/web(ID 11)を返すようにする。
func bindRepositories(t *testing.T, e githubEnv) {
	t.Helper()
	seedApp(t, e.repo, e.box, e.wsA, e.admin.ID)
	e.api.AppInstalls = []github.Installation{{ID: 8, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}
	e.api.Repos = map[github.InstallationID][]github.Repository{
		8: {{ID: 11, FullName: "your-org/web"}, {ID: 21, FullName: "your-org/api", Private: true}},
	}
}

// 候補の一覧は App のリポジトリを名前の順に返す(ID・名前・非公開か)。App が無い・連携が無効なら空。プロジェクトを
// 作れない閲覧者は 403、メンバーでなければ 404。
func TestGitHubAPI_Repositories(t *testing.T) {
	e := newGitHubEnv(t)
	path := githubPath(e.wsA) + "/repositories"
	for _, r := range []http.Handler{e.router, e.disabled} {
		w := request(r, http.MethodGet, path, "member", "")
		mustStatus(t, w, http.StatusOK, "no app")
		if strings.TrimSpace(w.Body.String()) != "[]" {
			t.Errorf("no app body = %s", w.Body.String())
		}
	}
	bindRepositories(t, e)
	w := request(e.router, http.MethodGet, path, "member", "")
	mustStatus(t, w, http.StatusOK, "list")
	got := decodeJSON[[]map[string]any](t, w)
	if len(got) != 2 || got[0]["fullName"] != "your-org/api" || got[0]["private"] != true || got[0]["id"] != float64(21) || got[1]["fullName"] != "your-org/web" {
		t.Errorf("list = %+v", got)
	}
	if _, ok := got[0]["installationId"]; ok || len(got[0]) != 3 {
		t.Errorf("list exposes extra fields: %+v", got[0])
	}
	mustStatus(t, request(e.router, http.MethodGet, path, "viewer", ""), http.StatusForbidden, "viewer")
	mustStatus(t, request(e.router, http.MethodGet, path, "outside", ""), http.StatusNotFound, "non-member")
}

// 作業するリポジトリの登録・一覧・変更・削除。登録・変更・削除は持ち主だけ(参加者は 403)。見えない非公開
// プロジェクトは 404。知らないリポジトリは 400、同じものの 2 回目は 409。
func TestWorkRepoAPI_CRUD(t *testing.T) {
	e := newGitHubEnv(t)
	base := workReposPath(e, e.pub.ID)

	w := request(e.router, http.MethodPost, base, "admin", `{"fullName":"your-org/api","description":"API"}`)
	mustStatus(t, w, http.StatusBadRequest, "no app")
	if !strings.Contains(w.Body.String(), "github not configured") {
		t.Errorf("no app body = %s", w.Body.String())
	}
	bindRepositories(t, e)

	w = request(e.router, http.MethodPost, base, "admin", `{"fullName":"Your-Org/API","description":" API のサーバ ","sandboxImage":"ghcr.io/your-org/img:1"}`)
	mustStatus(t, w, http.StatusCreated, "create")
	created := decodeJSON[apiWorkRepository](t, w)
	if created.FullName != "your-org/api" || created.Description != "API のサーバ" || created.SandboxImage != "ghcr.io/your-org/img:1" {
		t.Errorf("created = %+v", created)
	}
	if _, err := uuid.Parse(created.ID); err != nil {
		t.Errorf("id = %q", created.ID)
	}
	raw := decodeJSON[map[string]any](t, w)
	if len(raw) != 4 {
		t.Errorf("response exposes extra fields: %+v", raw)
	}

	w = request(e.router, http.MethodPost, base, "admin", `{"fullName":"your-org/api","description":"again"}`)
	mustStatus(t, w, http.StatusConflict, "duplicate")
	w = request(e.router, http.MethodPost, base, "admin", `{"fullName":"your-org/none","description":"x"}`)
	mustStatus(t, w, http.StatusBadRequest, "unknown")
	if !strings.Contains(w.Body.String(), "unknown repository") {
		t.Errorf("unknown body = %s", w.Body.String())
	}
	mustStatus(t, request(e.router, http.MethodPost, base, "admin", `{"fullName":"your-org/web","description":"x","sandboxImage":"bad image"}`),
		http.StatusBadRequest, "bad image")

	// 参加者は一覧を読めるが、変えられない。
	w = request(e.router, http.MethodGet, base, "member", "")
	mustStatus(t, w, http.StatusOK, "member list")
	if list := decodeJSON[[]apiWorkRepository](t, w); len(list) != 1 || list[0] != created {
		t.Errorf("member list = %+v", list)
	}
	one := base + "/" + created.ID
	mustStatus(t, request(e.router, http.MethodPost, base, "member", `{"fullName":"your-org/web","description":"x"}`), http.StatusForbidden, "member create")
	mustStatus(t, request(e.router, http.MethodPatch, one, "member", `{"description":"x"}`), http.StatusForbidden, "member update")
	mustStatus(t, request(e.router, http.MethodDelete, one, "member", ""), http.StatusForbidden, "member delete")

	// 見えない非公開プロジェクトと、メンバーでない人は 404。
	privBase := workReposPath(e, e.priv.ID)
	mustStatus(t, request(e.router, http.MethodGet, privBase, "member", ""), http.StatusNotFound, "private list")
	mustStatus(t, request(e.router, http.MethodPost, privBase, "member", `{"fullName":"your-org/web","description":"x"}`), http.StatusNotFound, "private create")
	mustStatus(t, request(e.router, http.MethodGet, base, "outside", ""), http.StatusNotFound, "outside list")
	// 別のプロジェクトの経路では 404。
	mustStatus(t, request(e.router, http.MethodPatch, privBase+"/"+created.ID, "admin", `{"description":"x"}`), http.StatusNotFound, "other project")

	w = request(e.router, http.MethodPatch, one, "admin", `{"sandboxImage":""}`)
	mustStatus(t, w, http.StatusOK, "update")
	if got := decodeJSON[apiWorkRepository](t, w); got.SandboxImage != "" || got.Description != "API のサーバ" {
		t.Errorf("updated = %+v", got)
	}
	mustStatus(t, request(e.router, http.MethodPatch, base+"/"+uuid.NewString(), "admin", `{"description":"x"}`), http.StatusNotFound, "update unknown")
	mustStatus(t, request(e.router, http.MethodDelete, one, "admin", ""), http.StatusNoContent, "delete")
	w = request(e.router, http.MethodGet, base, "admin", "")
	mustStatus(t, w, http.StatusOK, "list after delete")
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("after delete = %s", w.Body.String())
	}
	mustStatus(t, request(e.router, http.MethodDelete, one, "admin", ""), http.StatusNotFound, "delete again")
}

// GitHub 連携が無効なら、登録は 400(github not configured)。
func TestWorkRepoAPI_Disabled(t *testing.T) {
	e := newGitHubEnv(t)
	bindRepositories(t, e)
	w := request(e.disabled, http.MethodPost, workReposPath(e, e.pub.ID), "admin", `{"fullName":"your-org/api","description":"API"}`)
	mustStatus(t, w, http.StatusBadRequest, "disabled")
	if !strings.Contains(w.Body.String(), "github not configured") {
		t.Errorf("disabled body = %s", w.Body.String())
	}
}

// イメージを変えられるのはワークスペースの管理者だけ。member のオーナーは、イメージを作るとき・変えるとき(空にするのも
// 含む)に 403。イメージを送らない更新は通る。
func TestWorkRepoAPI_ImageAdminOnly(t *testing.T) {
	e := newGitHubEnv(t)
	bindRepositories(t, e)
	base := workReposPath(e, e.pub.ID)
	w := request(e.router, http.MethodPost, base, "admin", `{"fullName":"your-org/api","description":"API","sandboxImage":"ghcr.io/your-org/img:1"}`)
	mustStatus(t, w, http.StatusCreated, "admin create")
	one := base + "/" + decodeJSON[apiWorkRepository](t, w).ID
	if _, err := e.projects.TransferOwner(context.Background(), e.admin.ID, e.wsA, e.pub.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}

	mustStatus(t, request(e.router, http.MethodPost, base, "member", `{"fullName":"your-org/web","description":"x","sandboxImage":"ghcr.io/your-org/img:1"}`),
		http.StatusForbidden, "member create with image")
	mustStatus(t, request(e.router, http.MethodPost, base, "member", `{"fullName":"your-org/web","description":"x"}`), http.StatusCreated, "member create without image")
	mustStatus(t, request(e.router, http.MethodPatch, one, "member", `{"sandboxImage":"ghcr.io/your-org/img:2"}`), http.StatusForbidden, "member change image")
	mustStatus(t, request(e.router, http.MethodPatch, one, "member", `{"sandboxImage":""}`), http.StatusForbidden, "member clear image")
	w = request(e.router, http.MethodPatch, one, "member", `{"description":"説明だけ"}`)
	mustStatus(t, w, http.StatusOK, "member description only")
	if got := decodeJSON[apiWorkRepository](t, w); got.Description != "説明だけ" || got.SandboxImage != "ghcr.io/your-org/img:1" {
		t.Errorf("updated = %+v", got)
	}
}

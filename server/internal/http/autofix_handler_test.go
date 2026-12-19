package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func autofixPath(ws workspace.ID, p project.ID) string {
	return projectPath(ws, p) + "/autofix-settings"
}

// seedAutofixAgent はワークスペース A にエージェントを 1 つ作る(公開のプロジェクトなら見られる)。
func seedAutofixAgent(t *testing.T, e githubEnv) agent.Agent {
	t.Helper()
	n, _ := agent.NewName("fixer")
	d, _ := user.NewDisplayName("Fixer")
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: e.wsA, Name: n, DisplayName: d, Model: agent.DefaultModel}
	if err := e.agents.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

// まだ保存していない設定はオフで、選んだ値も時刻も返さず、警告は空の配列。変えられるかは行為者ごと(持ち主だけ)。
func TestAutofixHandler_GetDefaultsOff(t *testing.T) {
	e := newGitHubEnv(t)
	path := autofixPath(e.wsA, e.pub.ID)

	w := request(e.router, http.MethodGet, path, "admin", "")
	mustStatus(t, w, http.StatusOK, "owner get")
	raw := decodeJSON[map[string]any](t, w)
	if raw["enabled"] != false || raw["canManage"] != true || len(raw) != 3 {
		t.Errorf("owner body = %+v", raw)
	}
	if warnings, ok := raw["warnings"].([]any); !ok || len(warnings) != 0 {
		t.Errorf("warnings = %#v, want []", raw["warnings"])
	}

	w = request(e.router, http.MethodGet, path, "member", "")
	mustStatus(t, w, http.StatusOK, "participant get")
	if got := decodeJSON[map[string]any](t, w); got["enabled"] != false || got["canManage"] != false {
		t.Errorf("participant body = %+v", got)
	}
}

// 変えられるのはプロジェクトを管理できる人だけ。参加者はオンにするのもオフにするのも 403(入力の検証より先)。持ち主は
// オンにでき、サービスアカウントがメンバーの一覧に印付きで出る。
func TestAutofixHandler_PutRequiresManage(t *testing.T) {
	e := newGitHubEnv(t)
	path := autofixPath(e.wsA, e.pub.ID)
	mustStatus(t, request(e.router, http.MethodPut, path, "member",
		fmt.Sprintf(`{"enabled":true,"workRepositoryId":%q,"agentId":%q,"contactUserId":%q}`, uuid.NewString(), uuid.NewString(), uuid.NewString())),
		http.StatusForbidden, "participant enable")
	mustStatus(t, request(e.router, http.MethodPut, path, "member", `{"enabled":false}`), http.StatusForbidden, "participant disable")

	bindRepositories(t, e)
	w := request(e.router, http.MethodPost, workReposPath(e, e.pub.ID), "admin", `{"fullName":"your-org/api","description":"API"}`)
	mustStatus(t, w, http.StatusCreated, "register repository")
	repo := decodeJSON[apiWorkRepository](t, w)
	bot := seedAutofixAgent(t, e)
	body := fmt.Sprintf(`{"enabled":true,"workRepositoryId":%q,"agentId":%q,"contactUserId":%q}`,
		repo.ID, uuid.UUID(bot.ID).String(), uuid.UUID(e.member.ID).String())

	// 選ぶ値を省いてオンにすると 400。
	mustStatus(t, request(e.router, http.MethodPut, path, "admin", `{"enabled":true}`), http.StatusBadRequest, "owner enable without refs")

	w = request(e.router, http.MethodPut, path, "admin", body)
	mustStatus(t, w, http.StatusOK, "owner enable")
	got := decodeJSON[map[string]any](t, w)
	if got["enabled"] != true || got["workRepositoryId"] != repo.ID || got["agentId"] != uuid.UUID(bot.ID).String() ||
		got["contactUserId"] != uuid.UUID(e.member.ID).String() || got["enabledAt"] == nil || got["canManage"] != true {
		t.Errorf("enabled body = %+v", got)
	}

	w = request(e.router, http.MethodGet, "/api/workspaces/"+e.wsA.String()+"/members", "admin", "")
	mustStatus(t, w, http.StatusOK, "members")
	accounts := 0
	for _, m := range decodeJSON[[]map[string]any](t, w) {
		if m["serviceAccount"] == true {
			accounts++
		} else if m["serviceAccount"] != false {
			t.Errorf("member without serviceAccount: %+v", m)
		}
	}
	if accounts != 1 {
		t.Errorf("service accounts in the member list = %d, want 1", accounts)
	}
}

// 別のワークスペースの経路・メンバーでない人・見られない非公開プロジェクトは、読むのも変えるのも 404。
func TestAutofixHandler_CrossWorkspace404(t *testing.T) {
	e := newGitHubEnv(t)
	cases := []struct {
		name, token, path string
	}{
		{"other workspace", "adminB", autofixPath(e.wsB, e.pub.ID)},
		{"non-member", "outside", autofixPath(e.wsA, e.pub.ID)},
		{"invisible private project", "member", autofixPath(e.wsA, e.priv.ID)},
	}
	for _, c := range cases {
		mustStatus(t, request(e.router, http.MethodGet, c.path, c.token, ""), http.StatusNotFound, c.name+" get")
		mustStatus(t, request(e.router, http.MethodPut, c.path, c.token, `{"enabled":false}`), http.StatusNotFound, c.name+" put")
	}
}

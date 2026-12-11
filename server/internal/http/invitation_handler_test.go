package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

type apiInvitation struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	InvitedBy string    `json:"invitedBy"`
	ExpiresAt time.Time `json:"expiresAt"`
	Status    string    `json:"status"`
}

// dbVerifiedUser は確認済み(verified)かどうかを指定したメールアドレスを持つ利用者を保存する。
func dbVerifiedUser(t *testing.T, repo *db.UserRepository, sub, email string, verified bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject(sub)
	n, _ := user.NewDisplayName(sub)
	e, err := user.NewEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	u := user.Register(s, user.Profile{DisplayName: n, Email: e, HasEmail: true, EmailVerified: verified})
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func (e workspaceEnv) invite(t *testing.T, actor user.User, ws workspace.ID, email string) workspace.Invitation {
	t.Helper()
	em, err := user.NewEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := e.workspaces.Invite(context.Background(), actor.ID, ws, em)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func (e workspaceEnv) listInvitations(t *testing.T, token string, ws workspace.ID) []apiInvitation {
	t.Helper()
	w := request(e.router, http.MethodGet, "/api/workspaces/"+uuid.UUID(ws).String()+"/invitations", token, "")
	var list []apiInvitation
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("list invitations: %d %s, %v", w.Code, w.Body.String(), err)
	}
	return list
}

func TestInvitationAPI_NonMemberGets404(t *testing.T) {
	e := newWorkspaceEnv(t)
	inv := e.invite(t, e.admin, e.wsA.ID, "alice@example.com")
	type req struct{ method, path, body string }
	requestsFor := func(ws string) []req {
		base := "/api/workspaces/" + ws + "/invitations"
		target := base + "/" + inv.ID.String()
		return []req{
			{http.MethodGet, base, ""},
			{http.MethodPost, base, `{"email":"bob@example.com"}`},
			{http.MethodPost, target + "/resend", ""},
			{http.MethodDelete, target, ""},
		}
	}
	existing := requestsFor(uuid.UUID(e.wsA.ID).String())
	unknown := requestsFor(uuid.NewString())
	for i, r := range existing {
		w := request(e.router, r.method, r.path, "outside", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
		// 存在しないワークスペースと区別できない。
		u := unknown[i]
		wu := request(e.router, u.method, u.path, "outside", u.body)
		if wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s: existing %d %s vs unknown %d %s", r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	// 非メンバーの操作は何も変えていない。
	list := e.listInvitations(t, "admin", e.wsA.ID)
	if len(list) != 1 || list[0].Status != "pending" || !list[0].ExpiresAt.Equal(inv.ExpiresAt) {
		t.Errorf("invitations after: %+v", list)
	}
}

// A の管理者が A のパスで B の招待を再送・取り消ししても 404 になり、B の招待は変わらない。
func TestInvitationAPI_OtherWorkspaceInvitation(t *testing.T) {
	e := newWorkspaceEnv(t)
	ctx := context.Background()
	name, _ := workspace.NewName("B")
	wsB, err := e.workspaces.Create(ctx, e.outside.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	invB := e.invite(t, e.outside, wsB.ID, "alice@example.com")
	// 誤って再送が通れば期限が変わるよう、時計を進めておく。
	*e.now = e.now.Add(time.Hour)

	target := "/api/workspaces/" + uuid.UUID(e.wsA.ID).String() + "/invitations/" + invB.ID.String()
	for _, r := range []struct{ method, path string }{
		{http.MethodPost, target + "/resend"},
		{http.MethodDelete, target},
	} {
		w := request(e.router, r.method, r.path, "admin", "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
	}
	list := e.listInvitations(t, "outside", wsB.ID)
	if len(list) != 1 || list[0].ID != invB.ID.String() || list[0].Status != "pending" || !list[0].ExpiresAt.Equal(invB.ExpiresAt) {
		t.Errorf("B's invitation changed: %+v, want pending until %v", list, invB.ExpiresAt)
	}
}

func TestMyInvitations_OnlyMine(t *testing.T) {
	e := newWorkspaceEnv(t)
	dbVerifiedUser(t, e.userRepo, "alice", "alice@example.com", true)
	// bob のメールアドレスを名乗るが、確認されていない。
	dbVerifiedUser(t, e.userRepo, "mallory", "bob@example.com", false)
	inv := e.invite(t, e.admin, e.wsA.ID, "alice@example.com")
	e.invite(t, e.admin, e.wsA.ID, "bob@example.com")

	w := request(e.router, http.MethodGet, "/api/me/invitations", "alice", "")
	var mine []struct {
		ID            string    `json:"id"`
		WorkspaceID   string    `json:"workspaceId"`
		WorkspaceName string    `json:"workspaceName"`
		ExpiresAt     time.Time `json:"expiresAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &mine); err != nil || w.Code != http.StatusOK || len(mine) != 1 ||
		mine[0].ID != inv.ID.String() || mine[0].WorkspaceID != uuid.UUID(e.wsA.ID).String() || mine[0].WorkspaceName != "A" ||
		!mine[0].ExpiresAt.Equal(inv.ExpiresAt) {
		t.Errorf("alice: got %d %s, %v", w.Code, w.Body.String(), err)
	}
	for _, token := range []string{"mallory", "member"} {
		w := request(e.router, http.MethodGet, "/api/me/invitations", token, "")
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Errorf("%s: got %d %s, want 200 []", token, w.Code, w.Body.String())
		}
	}
	// 未確認のメールアドレスでは承認できない。
	w = request(e.router, http.MethodPost, "/api/me/invitations/"+inv.ID.String()+"/accept", "mallory", "")
	if w.Code != http.StatusNotFound {
		t.Errorf("accept by unverified: got %d %s, want 404", w.Code, w.Body.String())
	}
}

// 招待・重複・期限切れの表示・再送・承認がレスポンスの形どおりに通る。
func TestInvitationAPI_Lifecycle(t *testing.T) {
	e := newWorkspaceEnv(t)
	alice := dbVerifiedUser(t, e.userRepo, "alice", "alice@example.com", true)
	base := "/api/workspaces/" + uuid.UUID(e.wsA.ID).String() + "/invitations"

	w := request(e.router, http.MethodPost, base, "admin", `{"email":" Alice@Example.com "}`)
	var created apiInvitation
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated ||
		created.Email != "alice@example.com" || created.Status != "pending" || created.InvitedBy != e.admin.ID.String() ||
		!created.ExpiresAt.Equal(e.now.Add(24*time.Hour)) {
		t.Fatalf("create: got %d %s, %v", w.Code, w.Body.String(), err)
	}
	if w := request(e.router, http.MethodPost, base, "admin", `{"email":"alice@example.com"}`); w.Code != http.StatusConflict {
		t.Errorf("duplicate: got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, base, "admin", `{"email":"no-at-sign"}`); w.Code != http.StatusBadRequest {
		t.Errorf("invalid email: got %d %s, want 400", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, base, "member", `{"email":"bob@example.com"}`); w.Code != http.StatusForbidden {
		t.Errorf("by member: got %d %s, want 403", w.Code, w.Body.String())
	}

	*e.now = created.ExpiresAt
	if list := e.listInvitations(t, "admin", e.wsA.ID); len(list) != 1 || list[0].Status != "expired" {
		t.Errorf("expired: %+v", list)
	}
	accept := "/api/me/invitations/" + created.ID + "/accept"
	if w := request(e.router, http.MethodPost, accept, "alice", ""); w.Code != http.StatusConflict {
		t.Errorf("accept expired: got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, base+"/"+created.ID+"/resend", "admin", ""); w.Code != http.StatusOK {
		t.Fatalf("resend: got %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, accept, "member", ""); w.Code != http.StatusNotFound {
		t.Errorf("accept by other: got %d %s, want 404", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodPost, accept, "alice", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), uuid.UUID(e.wsA.ID).String()) {
		t.Fatalf("accept: got %d %s", w.Code, w.Body.String())
	}
	if list := e.listInvitations(t, "admin", e.wsA.ID); len(list) != 1 || list[0].Status != "accepted" {
		t.Errorf("accepted: %+v", list)
	}
	if w := request(e.router, http.MethodDelete, base+"/"+created.ID, "admin", ""); w.Code != http.StatusConflict {
		t.Errorf("revoke accepted: got %d %s, want 409", w.Code, w.Body.String())
	}
	scope, err := e.workspaces.Scope(context.Background(), alice.ID, e.wsA.ID)
	if err != nil || !scope.Role().IsMember() {
		t.Errorf("alice scope: %+v, %v", scope, err)
	}
}

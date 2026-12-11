package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func subscriptionPath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/subscription"
}

// subscribed は 200 を確かめて、レスポンスの subscribed を返す。
func subscribed(t *testing.T, w *httptest.ResponseRecorder) bool {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s, want 200", w.Code, w.Body.String())
	}
	var v struct {
		Subscribed *bool `json:"subscribed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Subscribed == nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return *v.Subscribed
}

// 非公開プロジェクトのタスクの購読は、参加者でないメンバーにもワークスペース管理者にも、参照・購読・解除のどれも 404。
// 別のワークスペースの人にも 404。
func TestSubscriptionAPI_PrivateHidden(t *testing.T) {
	e := newTaskEnv(t)
	cases := []struct {
		token string
		id    task.ID
	}{
		{"memberNP", e.privTask.ID},
		{"adminNP", e.privTask.ID},
		{"adminB", e.pubTask.ID},
	}
	for _, c := range cases {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			if w := request(e.router, method, subscriptionPath(e.wsA, c.id), c.token, ""); w.Code != http.StatusNotFound {
				t.Errorf("%s as %s: %d %s, want 404", method, c.token, w.Code, w.Body.String())
			}
		}
	}
	if !subscribed(t, request(e.router, http.MethodGet, subscriptionPath(e.wsA, e.privTask.ID), "owner", "")) {
		t.Error("the creator must be subscribed")
	}
}

// 見られる人は(Viewer でも)購読して解除できる。購読も解除も重ねてよい。
func TestSubscriptionAPI_PutDelete(t *testing.T) {
	e := newTaskEnv(t)
	path := subscriptionPath(e.wsA, e.pubTask.ID)
	for _, token := range []string{"memberNP", "viewer"} {
		if subscribed(t, request(e.router, http.MethodGet, path, token, "")) {
			t.Fatalf("%s: subscribed before PUT", token)
		}
		for range 2 {
			if !subscribed(t, request(e.router, http.MethodPut, path, token, "")) {
				t.Errorf("%s: PUT must answer subscribed", token)
			}
		}
		if !subscribed(t, request(e.router, http.MethodGet, path, token, "")) {
			t.Errorf("%s: not subscribed after PUT", token)
		}
		for range 2 {
			if subscribed(t, request(e.router, http.MethodDelete, path, token, "")) {
				t.Errorf("%s: DELETE must answer unsubscribed", token)
			}
		}
		if subscribed(t, request(e.router, http.MethodGet, path, token, "")) {
			t.Errorf("%s: subscribed after DELETE", token)
		}
	}
}

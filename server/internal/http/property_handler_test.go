package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type apiProperty struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Options []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Color    string `json:"color"`
		Archived bool   `json:"archived"`
	} `json:"options"`
	Position    int  `json:"position"`
	Archived    bool `json:"archived"`
	ProjectOnly bool `json:"projectOnly"`
}

type apiProjectProperty struct {
	Property apiProperty `json:"property"`
	Selected bool        `json:"selected"`
}

func propertiesBase(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/properties"
}

func projectPropertiesBase(ws workspace.ID, p project.ID) string {
	return projectPath(ws, p) + "/properties"
}

func createProperty(t *testing.T, router http.Handler, path, token, body string) apiProperty {
	t.Helper()
	w := request(router, http.MethodPost, path, token, body)
	var p apiProperty
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create property as %s: %d %s, %v", token, w.Code, w.Body.String(), err)
	}
	return p
}

func listSharedProperties(t *testing.T, router http.Handler, ws workspace.ID, token string) []apiProperty {
	t.Helper()
	w := request(router, http.MethodGet, propertiesBase(ws), token, "")
	var list []apiProperty
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("list properties as %s: %d %s, %v", token, w.Code, w.Body.String(), err)
	}
	return list
}

func listProjectProperties(t *testing.T, router http.Handler, ws workspace.ID, p project.ID, token string) []apiProjectProperty {
	t.Helper()
	w := request(router, http.MethodGet, projectPropertiesBase(ws, p), token, "")
	var list []apiProjectProperty
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("list project properties as %s: %d %s, %v", token, w.Code, w.Body.String(), err)
	}
	return list
}

// propertyRequests はプロパティの全経路を、本文を正しい形にして並べる(400 で先に弾かれないように)。
func propertyRequests(ws workspace.ID, p project.ID, id string) []projectReq {
	shared, own := propertiesBase(ws), projectPropertiesBase(ws, p)
	return []projectReq{
		{http.MethodGet, shared, ""},
		{http.MethodPost, shared, `{"name":"x","type":"text"}`},
		{http.MethodPatch, shared + "/" + id, `{"name":"x","archived":false}`},
		{http.MethodPut, shared + "/order", `{"ids":[]}`},
		{http.MethodGet, own, ""},
		{http.MethodPost, own, `{"name":"x","type":"text"}`},
		{http.MethodPatch, own + "/" + id, `{"name":"x","archived":false}`},
		{http.MethodPut, own + "/selection", `{"ids":[]}`},
		{http.MethodPut, own + "/order", `{"ids":[]}`},
	}
}

func TestPropertyAPI_NonMemberGets404(t *testing.T) {
	e := newProjectEnv(t)
	shared := createProperty(t, e.router, propertiesBase(e.wsA), "adminNP", `{"name":"メモ","type":"text"}`)
	existing := propertyRequests(e.wsA, e.pub.ID, shared.ID)
	unknown := propertyRequests(workspace.NewID(), e.pub.ID, shared.ID)
	for i, r := range existing {
		w := request(e.router, r.method, r.path, "outside", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
		u := unknown[i]
		wu := request(e.router, u.method, u.path, "outside", u.body)
		if wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s: existing %d %s vs unknown %d %s", r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	if got := listSharedProperties(t, e.router, e.wsA, "owner"); len(got) != 1 || got[0].Name != "メモ" {
		t.Errorf("properties after: %+v", got)
	}
}

// 参加者でないメンバーには、非公開プロジェクトの専用の定義が共通の一覧に出ず、プロジェクトの経路はすべて存在しない
// プロジェクトと同じ 404 になる。共通の経路で専用の定義の ID を PATCH しても、存在しない ID と同じ 404。何も変わらない。
func TestPropertyAPI_ProjectOnlyHidden(t *testing.T) {
	e := newProjectEnv(t)
	own := createProperty(t, e.router, projectPropertiesBase(e.wsA, e.private.ID), "owner", `{"name":"見積もり","type":"number"}`)
	if !own.ProjectOnly {
		t.Fatalf("project-only = %+v", own)
	}
	missing := uuid.NewString()
	for _, token := range []string{"adminNP", "memberNP"} {
		for _, p := range listSharedProperties(t, e.router, e.wsA, token) {
			if p.ID == own.ID {
				t.Errorf("%s: project-only property listed in shared list", token)
			}
		}
		hidden := propertyRequests(e.wsA, e.private.ID, own.ID)[4:]
		unknown := propertyRequests(e.wsA, project.NewID(), own.ID)[4:]
		for i, r := range hidden {
			w := request(e.router, r.method, r.path, token, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404 not_found", token, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			wu := request(e.router, u.method, u.path, token, u.body)
			if wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s %s: hidden %d %s vs unknown %d %s", token, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
		patch := func(id string) *httptest.ResponseRecorder {
			return request(e.router, http.MethodPatch, propertiesBase(e.wsA)+"/"+id, token, `{"name":"hijacked","archived":true}`)
		}
		w, wu := patch(own.ID), patch(missing)
		if w.Code != http.StatusNotFound || wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s shared PATCH of project-only: %d %s vs missing %d %s", token, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	got := listProjectProperties(t, e.router, e.wsA, e.private.ID, "owner")
	if len(got) != 1 || got[0].Property.Name != "見積もり" || got[0].Property.Archived {
		t.Errorf("project-only property changed: %+v", got)
	}
}

// 共通の定義の作成・変更・並べ替えはワークスペースの管理者だけ。member は 403。
func TestPropertyAPI_SharedRequiresAdmin(t *testing.T) {
	e := newProjectEnv(t)
	shared := createProperty(t, e.router, propertiesBase(e.wsA), "adminNP", `{"name":"メモ","type":"text"}`)
	for _, r := range []projectReq{
		{http.MethodPost, propertiesBase(e.wsA), `{"name":"x","type":"text"}`},
		{http.MethodPatch, propertiesBase(e.wsA) + "/" + shared.ID, `{"name":"x","archived":false}`},
		{http.MethodPut, propertiesBase(e.wsA) + "/order", `{"ids":["` + shared.ID + `"]}`},
	} {
		w := request(e.router, r.method, r.path, "memberPub", r.body)
		if w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
			t.Errorf("%s %s: got %d %s, want 403 forbidden", r.method, r.path, w.Code, w.Body.String())
		}
	}
	if got := listSharedProperties(t, e.router, e.wsA, "memberPub"); len(got) != 1 || got[0].Name != "メモ" {
		t.Errorf("properties after: %+v", got)
	}
}

// 共通の定義の作成・選択肢の変更・並べ替え、プロジェクトでの選択、専用の定義の作成・変更がレスポンスの形どおりに通る。
// 公開プロジェクトの参加者(participant)は一覧を読めるが、専用の定義の作成と選択はできない。
func TestPropertyAPI_Lifecycle(t *testing.T) {
	e := newProjectEnv(t)
	base := propertiesBase(e.wsA)
	prio := createProperty(t, e.router, base, "adminNP",
		`{"name":"優先度","type":"single_select","options":[{"name":"高","color":"#FF0000"},{"name":"低","color":"#0000ff"}]}`)
	if prio.Type != "single_select" || len(prio.Options) != 2 || prio.Options[0].Color != "#ff0000" || prio.Position != 0 || prio.ProjectOnly {
		t.Errorf("created = %+v", prio)
	}
	memo := createProperty(t, e.router, base, "adminNP", `{"name":"メモ","type":"text"}`)
	if memo.Position != 1 || len(memo.Options) != 0 {
		t.Errorf("memo = %+v", memo)
	}
	if w := request(e.router, http.MethodPost, base, "adminNP", `{"name":"x","type":"select"}`); w.Code != http.StatusBadRequest {
		t.Errorf("unknown type: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, base, "adminNP", `{"name":"メモ","type":"text"}`); w.Code != http.StatusConflict {
		t.Errorf("duplicate name: %d %s", w.Code, w.Body.String())
	}

	// 既存の選択肢を欠くと 400。全部を含めればアーカイブと追加ができる。
	high, low := prio.Options[0], prio.Options[1]
	if w := request(e.router, http.MethodPatch, base+"/"+prio.ID, "adminNP", `{"name":"優先度","archived":false,"options":[{"id":"`+high.ID+`","name":"高","color":"#ff0000"}]}`); w.Code != http.StatusBadRequest {
		t.Errorf("drop option: %d %s", w.Code, w.Body.String())
	}
	w := request(e.router, http.MethodPatch, base+"/"+prio.ID, "adminNP",
		`{"name":"重要度","archived":false,"options":[{"id":"`+low.ID+`","name":"低","color":"#0000ff","archived":true},{"id":"`+high.ID+`","name":"高","color":"#ff0000"},{"name":"中","color":"#00ff00"}]}`)
	var updated apiProperty
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || w.Code != http.StatusOK {
		t.Fatalf("update: %d %s", w.Code, w.Body.String())
	}
	if updated.Name != "重要度" || len(updated.Options) != 3 || updated.Options[0].ID != low.ID || !updated.Options[0].Archived || updated.Options[2].Name != "中" {
		t.Errorf("updated = %+v", updated)
	}

	w = request(e.router, http.MethodPut, base+"/order", "adminNP", `{"ids":["`+memo.ID+`","`+prio.ID+`"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("reorder: %d %s", w.Code, w.Body.String())
	}
	if got := listSharedProperties(t, e.router, e.wsA, "viewerPub"); len(got) != 2 || got[0].ID != memo.ID || got[1].ID != prio.ID {
		t.Errorf("order after reorder: %+v", got)
	}

	own := projectPropertiesBase(e.wsA, e.pub.ID)
	if w := request(e.router, http.MethodPost, own, "memberPub", `{"name":"x","type":"text"}`); w.Code != http.StatusForbidden {
		t.Errorf("participant creates project-only: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPut, own+"/selection", "memberPub", `{"ids":["`+prio.ID+`"]}`); w.Code != http.StatusForbidden {
		t.Errorf("participant selects: %d %s", w.Code, w.Body.String())
	}
	est := createProperty(t, e.router, own, "owner", `{"name":"見積もり","type":"number"}`)
	if w := request(e.router, http.MethodPut, own+"/selection", "owner", `{"ids":["`+est.ID+`"]}`); w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
		t.Errorf("select project-only: %d %s", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodPut, own+"/selection", "owner", `{"ids":["`+prio.ID+`"]}`)
	var selected []apiProjectProperty
	if err := json.Unmarshal(w.Body.Bytes(), &selected); err != nil || w.Code != http.StatusOK {
		t.Fatalf("select: %d %s", w.Code, w.Body.String())
	}
	got := listProjectProperties(t, e.router, e.wsA, e.pub.ID, "memberPub")
	if len(got) != 3 || got[0].Property.ID != memo.ID || got[0].Selected || got[1].Property.ID != prio.ID || !got[1].Selected ||
		got[2].Property.ID != est.ID || !got[2].Property.ProjectOnly || got[2].Selected {
		t.Errorf("project properties = %+v", got)
	}

	w = request(e.router, http.MethodPatch, own+"/"+est.ID, "owner", `{"name":"工数","archived":true}`)
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || w.Code != http.StatusOK || updated.Name != "工数" || !updated.Archived {
		t.Errorf("update project-only: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPatch, own+"/"+prio.ID, "owner", `{"name":"x","archived":false}`); w.Code != http.StatusNotFound {
		t.Errorf("project route PATCH of shared: %d %s", w.Code, w.Body.String())
	}
}

// 専用の定義の並べ替えはオーナー相当だけで、プロジェクトの一覧の専用の定義の順が変わる。全部の並べ替えでなければ 400。
func TestPropertyAPI_ReorderProjectOnly(t *testing.T) {
	e := newProjectEnv(t)
	own := projectPropertiesBase(e.wsA, e.pub.ID)
	a := createProperty(t, e.router, own, "owner", `{"name":"A","type":"text"}`)
	b := createProperty(t, e.router, own, "owner", `{"name":"B","type":"text"}`)
	if w := request(e.router, http.MethodPut, own+"/order", "memberPub", `{"ids":["`+b.ID+`","`+a.ID+`"]}`); w.Code != http.StatusForbidden {
		t.Errorf("participant reorders: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPut, own+"/order", "owner", `{"ids":["`+b.ID+`"]}`); w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
		t.Errorf("partial ids: %d %s", w.Code, w.Body.String())
	}
	w := request(e.router, http.MethodPut, own+"/order", "owner", `{"ids":["`+b.ID+`","`+a.ID+`"]}`)
	var list []apiProjectProperty
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("reorder: %d %s", w.Code, w.Body.String())
	}
	got := listProjectProperties(t, e.router, e.wsA, e.pub.ID, "memberPub")
	if len(got) != 2 || got[0].Property.ID != b.ID || got[1].Property.ID != a.ID || got[0].Property.Position != 0 {
		t.Errorf("project properties after reorder = %+v", got)
	}
}

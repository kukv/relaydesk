package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type apiComment struct {
	ID       string  `json:"id"`
	TaskID   string  `json:"taskId"`
	ParentID *string `json:"parentId"`
	Author   struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"author"`
	Body     string  `json:"body"`
	Deleted  bool    `json:"deleted"`
	EditedAt *string `json:"editedAt"`
	Mentions []struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"mentions"`
}

func commentsPath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/comments"
}

func commentPath(ws workspace.ID, id string) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/comments/" + id
}

func decodeComment(t *testing.T, w *httptest.ResponseRecorder) apiComment {
	t.Helper()
	var v apiComment
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

func decodeComments(t *testing.T, w *httptest.ResponseRecorder) []apiComment {
	t.Helper()
	var v []apiComment
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

// postComment は token の利用者として id のタスクにコメントを書き、201 を確かめて返す。
func postComment(t *testing.T, router http.Handler, ws workspace.ID, id task.ID, token, body string) apiComment {
	t.Helper()
	w := request(router, http.MethodPost, commentsPath(ws, id), token, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("post comment as %s: %d %s", token, w.Code, w.Body.String())
	}
	return decodeComment(t, w)
}

// commentRequests はタスク id とそのコメント cid に対する 4 経路を、本文を正しい形にして並べる。
func commentRequests(ws workspace.ID, id task.ID, cid string) []projectReq {
	return []projectReq{
		{http.MethodGet, commentsPath(ws, id), ""},
		{http.MethodPost, commentsPath(ws, id), `{"body":"x"}`},
		{http.MethodPatch, commentPath(ws, cid), `{"body":"x"}`},
		{http.MethodDelete, commentPath(ws, cid), ""},
	}
}

// 非公開プロジェクトのタスクのコメントは、参加者でないメンバーにもワークスペース管理者にも、一覧・作成・編集・削除の
// どれも 404。
func TestCommentAPI_PrivateProjectHidden(t *testing.T) {
	e := newTaskEnv(t)
	c := postComment(t, e.router, e.wsA, e.privTask.ID, "owner", `{"body":"非公開の話"}`)

	for _, token := range []string{"memberNP", "adminNP"} {
		for _, r := range commentRequests(e.wsA, e.privTask.ID, c.ID) {
			if w := request(e.router, r.method, r.path, token, r.body); w.Code != http.StatusNotFound {
				t.Errorf("%s %s as %s: %d %s, want 404", r.method, r.path, token, w.Code, w.Body.String())
			}
		}
	}
	if w := request(e.router, http.MethodGet, commentsPath(e.wsA, e.privTask.ID), "owner", ""); w.Code != http.StatusOK || len(decodeComments(t, w)) != 1 {
		t.Errorf("owner's list: %d %s", w.Code, w.Body.String())
	}
}

// 公開プロジェクトのタスクを非公開プロジェクトへ移すと、参加者でない人には、自分が書いたコメントも含めて一覧・作成・
// 編集・削除のどれも 404 になる。
func TestCommentAPI_HiddenAfterMoveToPrivate(t *testing.T) {
	e := newTaskEnv(t)
	mine := postComment(t, e.router, e.wsA, e.pubTask.ID, "memberNP", `{"body":"書いた"}`)
	w := request(e.router, http.MethodPost, taskPath(e.wsA, e.pubTask.ID)+"/move", "owner", `{"projectId":"`+e.priv.ID.String()+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	for _, r := range commentRequests(e.wsA, e.pubTask.ID, mine.ID) {
		if w := request(e.router, r.method, r.path, "memberNP", r.body); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d %s, want 404", r.method, r.path, w.Code, w.Body.String())
		}
	}
	w = request(e.router, http.MethodGet, commentsPath(e.wsA, e.pubTask.ID), "owner", "")
	if list := decodeComments(t, w); w.Code != http.StatusOK || len(list) != 1 || list[0].ID != mine.ID {
		t.Errorf("owner's list after move: %d %s", w.Code, w.Body.String())
	}
}

// 本人でない人(ワークスペース管理者を含む)と Viewer はコメントを編集・削除できず 403。本人は編集でき、編集日時が付く。
func TestCommentAPI_EditByOtherIs403(t *testing.T) {
	e := newTaskEnv(t)
	c := postComment(t, e.router, e.wsA, e.pubTask.ID, "owner", `{"body":"本人"}`)
	if c.EditedAt != nil {
		t.Errorf("new comment has editedAt %v", *c.EditedAt)
	}
	for _, token := range []string{"memberNP", "adminNP", "viewer"} {
		if w := request(e.router, http.MethodPatch, commentPath(e.wsA, c.ID), token, `{"body":"横取り"}`); w.Code != http.StatusForbidden {
			t.Errorf("patch as %s: %d %s, want 403", token, w.Code, w.Body.String())
		}
		if w := request(e.router, http.MethodDelete, commentPath(e.wsA, c.ID), token, ""); w.Code != http.StatusForbidden {
			t.Errorf("delete as %s: %d %s, want 403", token, w.Code, w.Body.String())
		}
	}
	if w := request(e.router, http.MethodPost, commentsPath(e.wsA, e.pubTask.ID), "viewer", `{"body":"x"}`); w.Code != http.StatusForbidden {
		t.Errorf("post as viewer: %d %s, want 403", w.Code, w.Body.String())
	}
	w := request(e.router, http.MethodPatch, commentPath(e.wsA, c.ID), "owner", `{"body":"直した"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("patch as owner: %d %s", w.Code, w.Body.String())
	}
	if got := decodeComment(t, w); got.Body != "直した" || got.EditedAt == nil {
		t.Errorf("edited = %+v", got)
	}
}

// 消したコメントは、本文とメンションを空にして削除済みの印を残し、返信の並びは崩れない。消したコメントは直せず
// 消せない(404)。
func TestCommentAPI_DeletedKeepsPlaceholder(t *testing.T) {
	e := newTaskEnv(t)
	mention := "<@user:" + uuid.UUID(e.memberNP.ID).String() + ">"
	root := postComment(t, e.router, e.wsA, e.pubTask.ID, "owner", `{"body":"`+mention+` 見て"}`)
	if len(root.Mentions) != 1 || root.Mentions[0].Kind != "user" || root.Mentions[0].ID != uuid.UUID(e.memberNP.ID).String() {
		t.Errorf("mentions = %+v", root.Mentions)
	}
	reply := postComment(t, e.router, e.wsA, e.pubTask.ID, "memberNP", `{"body":"見た","parentId":"`+root.ID+`"}`)
	if reply.ParentID == nil || *reply.ParentID != root.ID {
		t.Errorf("reply parent = %v", reply.ParentID)
	}
	if w := request(e.router, http.MethodDelete, commentPath(e.wsA, root.ID), "owner", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}

	w := request(e.router, http.MethodGet, commentsPath(e.wsA, e.pubTask.ID), "memberNP", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	list := decodeComments(t, w)
	if len(list) != 2 || list[0].ID != root.ID || list[1].ID != reply.ID {
		t.Fatalf("list = %+v", list)
	}
	if got := list[0]; !got.Deleted || got.Body != "" || got.Mentions == nil || len(got.Mentions) != 0 {
		t.Errorf("deleted = %+v", got)
	}
	if got := list[1]; got.Deleted || got.ParentID == nil || *got.ParentID != root.ID {
		t.Errorf("reply = %+v", got)
	}
	if w := request(e.router, http.MethodPatch, commentPath(e.wsA, root.ID), "owner", `{"body":"戻す"}`); w.Code != http.StatusNotFound {
		t.Errorf("patch deleted: %d %s, want 404", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, commentPath(e.wsA, root.ID), "owner", ""); w.Code != http.StatusNotFound {
		t.Errorf("delete deleted: %d %s, want 404", w.Code, w.Body.String())
	}
}

// 別のタスクのコメント・無いコメント・見えないコメントへの返信は、区別せず 400。
func TestCommentAPI_ReplyOfOtherTaskIs400(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"もう一つ"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create task: %d %s", w.Code, w.Body.String())
	}
	other := decodeTask(t, w)
	onOther := postComment(t, e.router, e.wsA, task.ID(uuid.MustParse(other.ID)), "owner", `{"body":"別のタスク"}`)
	onPriv := postComment(t, e.router, e.wsA, e.privTask.ID, "owner", `{"body":"非公開"}`)

	for name, parent := range map[string]string{"別のタスク": onOther.ID, "無い": uuid.NewString(), "見えない": onPriv.ID} {
		w := request(e.router, http.MethodPost, commentsPath(e.wsA, e.pubTask.ID), "memberNP", `{"body":"返信","parentId":"`+parent+`"}`)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, w.Code, w.Body.String())
		}
	}
}

// ルールのコメントは JSON に ruleId があり、author が無く、本文のメンションも読まない。人は編集・削除できず 403。
func TestCommentAPI_RuleAuthor(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	rule := uuid.New()
	b, _ := comment.NewBody("<@user:" + uuid.UUID(e.memberNP.ID).String() + "> 自動のコメント")
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		_, err := e.comments.PostAutomation(ctx, e.wsA, e.pub.ID, rule, e.pubTask.ID, b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	w := request(e.router, http.MethodGet, commentsPath(e.wsA, e.pubTask.ID), "owner", "")
	var raw []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || w.Code != http.StatusOK || len(raw) != 1 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	if _, ok := raw[0]["author"]; ok {
		t.Errorf("author があってはならない: %v", raw[0])
	}
	if raw[0]["ruleId"] != rule.String() {
		t.Errorf("ruleId = %v, want %s", raw[0]["ruleId"], rule)
	}
	if ms, ok := raw[0]["mentions"].([]any); !ok || len(ms) != 0 {
		t.Errorf("mentions = %v, want []", raw[0]["mentions"])
	}
	id, _ := raw[0]["id"].(string)
	for _, r := range commentRequests(e.wsA, e.pubTask.ID, id)[2:] {
		if w := request(e.router, r.method, r.path, "owner", r.body); w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s, want 403", r.method, r.path, w.Code, w.Body.String())
		}
	}
	// 人のコメントには ruleId が無い。
	w = request(e.router, http.MethodPost, commentsPath(e.wsA, e.pubTask.ID), "owner", `{"body":"人"}`)
	if !strings.Contains(w.Body.String(), `"author"`) || strings.Contains(w.Body.String(), `"ruleId"`) {
		t.Errorf("human's comment: %s", w.Body.String())
	}
}

// recordingComments は Create に渡された指定を覚える CommentManager のフェイク。ほかのメソッドは呼ばれたら panic する。
type recordingComments struct {
	CommentManager
	created   bool
	overrides map[agent.ID]agentrun.Override
}

func (f *recordingComments) Create(_ context.Context, _ user.ID, _ workspace.ID, id task.ID, _ comment.ID, _ bool, body comment.Body, overrides map[agent.ID]agentrun.Override) (appcomment.CommentRecord, error) {
	f.created = true
	f.overrides = overrides
	return appcomment.CommentRecord{Comment: comment.Comment{ID: comment.NewID(), TaskID: id, Body: body}}, nil
}

// newCommentFakeRouter はコメントの操作をフェイクに渡すルータを組む(利用者 member だけがいる)。
func newCommentFakeRouter(t *testing.T) (http.Handler, *recordingComments) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := usertest.NewUsers()
	seedUser(t, repo, "member", "Member", "member@example.com", false)
	users := appuser.NewService(repo, usertest.Tx{}, nil)
	fake := &recordingComments{}
	return NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Users: users, Comments: fake}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	}), fake
}

// agentOptions はエージェントごとの map になって Create に渡る。省略した項目はゼロ値(指定なし)のまま。
func TestCreateTaskCommentPassesAgentOptions(t *testing.T) {
	r, fake := newCommentFakeRouter(t)
	ws, tk := workspace.ID(uuid.New()), task.NewID()
	a, b := agent.NewID(), agent.NewID()
	body := `{"body":"x","agentOptions":[` +
		`{"agentId":"` + a.String() + `","model":"claude-haiku-5-5","effort":"low","mode":"explore"},` +
		`{"agentId":"` + b.String() + `","effort":"max"}]}`
	mustStatus(t, request(r, http.MethodPost, commentsPath(ws, tk), "member", body), http.StatusCreated, "create")
	want := map[agent.ID]agentrun.Override{
		a: {Model: agent.ModelHaiku55, Effort: agent.EffortLow, Mode: agentrun.ModeExplore},
		b: {Effort: agent.EffortMax},
	}
	if len(fake.overrides) != len(want) || fake.overrides[a] != want[a] || fake.overrides[b] != want[b] {
		t.Errorf("overrides = %+v, want %+v", fake.overrides, want)
	}
}

// 不正な値の指定は 400(validation)で、コメントを作らない。
func TestCreateTaskCommentRejectsInvalidAgentOption(t *testing.T) {
	a := agent.NewID().String()
	for name, opt := range map[string]string{
		"effort": `{"agentId":"` + a + `","effort":"ultra"}`,
		"model":  `{"agentId":"` + a + `","model":"gpt-5"}`,
		"mode":   `{"agentId":"` + a + `","mode":"write"}`,
	} {
		r, fake := newCommentFakeRouter(t)
		w := request(r, http.MethodPost, commentsPath(workspace.ID(uuid.New()), task.NewID()), "member", `{"body":"x","agentOptions":[`+opt+`]}`)
		mustStatus(t, w, http.StatusBadRequest, name)
		if c := errorCode(t, w); c != "validation" {
			t.Errorf("%s: code = %q", name, c)
		}
		if fake.created {
			t.Errorf("%s: comment created", name)
		}
	}
}

// 同じ agentId の指定が 2 つあれば 400(validation)で、コメントを作らない。
func TestCreateTaskCommentRejectsDuplicateAgentOption(t *testing.T) {
	r, fake := newCommentFakeRouter(t)
	a := agent.NewID().String()
	body := `{"body":"x","agentOptions":[{"agentId":"` + a + `","effort":"low"},{"agentId":"` + a + `","effort":"max"}]}`
	w := request(r, http.MethodPost, commentsPath(workspace.ID(uuid.New()), task.NewID()), "member", body)
	mustStatus(t, w, http.StatusBadRequest, "duplicate")
	if c := errorCode(t, w); c != "validation" {
		t.Errorf("code = %q", c)
	}
	if fake.created {
		t.Error("comment created")
	}
}

// 21 件以上の指定は 400(validation)で、コメントを作らない。
func TestCreateTaskCommentRejectsTooManyAgentOptions(t *testing.T) {
	r, fake := newCommentFakeRouter(t)
	opts := make([]string, 21)
	for i := range opts {
		opts[i] = `{"agentId":"` + agent.NewID().String() + `"}`
	}
	w := request(r, http.MethodPost, commentsPath(workspace.ID(uuid.New()), task.NewID()), "member", `{"body":"x","agentOptions":[`+strings.Join(opts, ",")+`]}`)
	mustStatus(t, w, http.StatusBadRequest, "too many")
	if c := errorCode(t, w); c != "validation" {
		t.Errorf("code = %q", c)
	}
	if fake.created {
		t.Error("comment created")
	}
}

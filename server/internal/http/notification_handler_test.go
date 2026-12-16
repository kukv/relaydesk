package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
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

func notificationsPath(ws workspace.ID) string {
	return "/api/workspaces/" + ws.String() + "/notifications"
}

type apiNotification struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	TaskID       string  `json:"taskId"`
	TaskKey      string  `json:"taskKey"`
	TaskTitle    string  `json:"taskTitle"`
	CommentID    *string `json:"commentId"`
	Read         bool    `json:"read"`
	SnoozedUntil *string `json:"snoozedUntil"`
	Actor        struct {
		Kind      string `json:"kind"`
		Principal *struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		} `json:"principal"`
	} `json:"actor"`
}

// inbox は token の通知の一覧を query で引き、200 を確かめて返す。
func inbox(t *testing.T, e taskEnv, token, query string) []apiNotification {
	t.Helper()
	w := request(e.router, http.MethodGet, notificationsPath(e.wsA)+query, token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("list %s as %s: %d %s", query, token, w.Code, w.Body.String())
	}
	var v []apiNotification
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

func unreadCount(t *testing.T, e taskEnv, token string) int {
	t.Helper()
	w := request(e.router, http.MethodGet, notificationsPath(e.wsA)+"/unread-count", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("unread count as %s: %d %s", token, w.Code, w.Body.String())
	}
	var v struct {
		Count *int `json:"count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Count == nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return *v.Count
}

func patchNotification(e taskEnv, token, id, body string) *httptest.ResponseRecorder {
	return request(e.router, http.MethodPatch, notificationsPath(e.wsA)+"/"+id, token, body)
}

func decodeNotification(t *testing.T, w *httptest.ResponseRecorder) apiNotification {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s, want 200", w.Code, w.Body.String())
	}
	var v apiNotification
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

// assignMemberNP は owner が memberNP をタスク id の担当にして、memberNP に assigned を 1 件届ける。
func assignMemberNP(t *testing.T, e taskEnv, id task.ID) {
	t.Helper()
	body := `{"assignees":[{"kind":"user","id":"` + uuid.UUID(e.memberNP.ID).String() + `"}]}`
	if w := request(e.router, http.MethodPatch, taskPath(e.wsA, id), "owner", body); w.Code != http.StatusOK {
		t.Fatalf("assign: %d %s", w.Code, w.Body.String())
	}
}

func setPrivParticipant(t *testing.T, e taskEnv, method string) {
	t.Helper()
	path := projectPath(e.wsA, e.priv.ID) + "/participants/user/" + uuid.UUID(e.memberNP.ID).String()
	if w := request(e.router, method, path, "owner", ""); w.Code >= 300 {
		t.Fatalf("%s participant: %d %s", method, w.Code, w.Body.String())
	}
}

// 担当にしたタスクを非公開のプロジェクトへ移すと、見られなくなった人の受信箱から消え、未読数も減り、PATCH は 404。
func TestInbox_HiddenAfterMoveToPrivate(t *testing.T) {
	e := newTaskEnv(t)
	assignMemberNP(t, e, e.pubTask.ID)
	got := inbox(t, e, "memberNP", "")
	if len(got) != 1 || got[0].Kind != "assigned" || got[0].TaskID != e.pubTask.ID.String() || got[0].TaskKey != "PUB-1" ||
		got[0].TaskTitle != "公開のタスク" || got[0].Read || got[0].CommentID != nil {
		t.Fatalf("inbox = %+v", got)
	}
	if got[0].Actor.Kind != "user" || got[0].Actor.Principal == nil || got[0].Actor.Principal.Kind != "user" {
		t.Errorf("actor = %+v", got[0].Actor)
	}
	if n := unreadCount(t, e, "memberNP"); n != 1 {
		t.Fatalf("unread = %d, want 1", n)
	}
	if w := request(e.router, http.MethodPost, taskPath(e.wsA, e.pubTask.ID)+"/move", "owner", `{"projectId":"`+e.priv.ID.String()+`"}`); w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	if got := inbox(t, e, "memberNP", ""); len(got) != 0 {
		t.Errorf("inbox after move = %+v", got)
	}
	if n := unreadCount(t, e, "memberNP"); n != 0 {
		t.Errorf("unread after move = %d, want 0", n)
	}
	if w := patchNotification(e, "memberNP", got[0].ID, `{"read":true}`); w.Code != http.StatusNotFound {
		t.Errorf("patch after move: %d %s, want 404", w.Code, w.Body.String())
	}
}

// 非公開のプロジェクトの参加者から外れると、そのタスクの通知は受信箱からも未読数からも消え、PATCH は 404。
func TestInbox_HiddenAfterParticipantRemoved(t *testing.T) {
	e := newTaskEnv(t)
	setPrivParticipant(t, e, http.MethodPut)
	assignMemberNP(t, e, e.privTask.ID)
	got := inbox(t, e, "memberNP", "")
	if len(got) != 1 || got[0].TaskKey != "PRIV-1" {
		t.Fatalf("inbox = %+v", got)
	}
	setPrivParticipant(t, e, http.MethodDelete)
	if got := inbox(t, e, "memberNP", ""); len(got) != 0 {
		t.Errorf("inbox after removal = %+v", got)
	}
	if n := unreadCount(t, e, "memberNP"); n != 0 {
		t.Errorf("unread after removal = %d, want 0", n)
	}
	if w := patchNotification(e, "memberNP", got[0].ID, `{"read":true}`); w.Code != http.StatusNotFound {
		t.Errorf("patch after removal: %d %s, want 404", w.Code, w.Body.String())
	}
}

// 他人の通知は、同じワークスペースの人(タスクを見られても)にも、別のワークスペースの人にも 404。存在しない ID も 404。
func TestInbox_OtherUsersNotificationIs404(t *testing.T) {
	e := newTaskEnv(t)
	assignMemberNP(t, e, e.pubTask.ID)
	id := inbox(t, e, "memberNP", "")[0].ID
	for _, token := range []string{"owner", "adminNP", "viewer"} {
		if w := patchNotification(e, token, id, `{"read":true}`); w.Code != http.StatusNotFound {
			t.Errorf("as %s: %d %s, want 404", token, w.Code, w.Body.String())
		}
		if got := inbox(t, e, token, ""); len(got) != 0 {
			t.Errorf("%s sees %+v", token, got)
		}
	}
	if w := request(e.router, http.MethodPatch, notificationsPath(e.wsB)+"/"+id, "memberNP", `{"read":true}`); w.Code != http.StatusNotFound {
		t.Errorf("via another workspace: %d %s, want 404", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPatch, notificationsPath(e.wsA)+"/"+id, "adminB", `{"read":true}`); w.Code != http.StatusNotFound {
		t.Errorf("non-member: %d %s, want 404", w.Code, w.Body.String())
	}
	if w := patchNotification(e, "memberNP", uuid.NewString(), `{"read":true}`); w.Code != http.StatusNotFound {
		t.Errorf("unknown id: %d %s, want 404", w.Code, w.Body.String())
	}
	if n := unreadCount(t, e, "memberNP"); n != 1 {
		t.Errorf("memberNP's unread = %d, want 1", n)
	}
}

// スヌーズ中は受信箱にも未読数にも出ずスヌーズの一覧に出て、期限ちょうどになると受信箱に戻る。既読・未読と
// スヌーズの解除(null)も PATCH でできる。
func TestInbox_SnoozedMovesToSnoozedView(t *testing.T) {
	e := newTaskEnv(t)
	assignMemberNP(t, e, e.pubTask.ID)
	id := inbox(t, e, "memberNP", "")[0].ID
	until := e.clock.Add(time.Hour)
	n := decodeNotification(t, patchNotification(e, "memberNP", id, `{"snoozedUntil":"`+until.Format(time.RFC3339)+`"}`))
	if n.SnoozedUntil == nil {
		t.Fatalf("snoozedUntil missing: %+v", n)
	}
	if got, err := time.Parse(time.RFC3339, *n.SnoozedUntil); err != nil || !got.Equal(until) {
		t.Errorf("snoozedUntil = %s, want %s", *n.SnoozedUntil, until)
	}
	if got := inbox(t, e, "memberNP", ""); len(got) != 0 {
		t.Errorf("inbox while snoozed = %+v", got)
	}
	if c := unreadCount(t, e, "memberNP"); c != 0 {
		t.Errorf("unread while snoozed = %d, want 0", c)
	}
	if got := inbox(t, e, "memberNP", "?view=snoozed"); len(got) != 1 || got[0].ID != id {
		t.Errorf("snoozed view = %+v", got)
	}

	*e.clock = until
	if got := inbox(t, e, "memberNP", "?view=inbox"); len(got) != 1 || got[0].ID != id {
		t.Errorf("inbox after snooze ends = %+v", got)
	}
	if got := inbox(t, e, "memberNP", "?view=snoozed"); len(got) != 0 {
		t.Errorf("snoozed view after snooze ends = %+v", got)
	}
	if c := unreadCount(t, e, "memberNP"); c != 1 {
		t.Errorf("unread after snooze ends = %d, want 1", c)
	}

	// スヌーズし直してから null で解くと、すぐ受信箱に戻る。
	again := e.clock.Add(time.Hour).Format(time.RFC3339)
	decodeNotification(t, patchNotification(e, "memberNP", id, `{"snoozedUntil":"`+again+`"}`))
	if n := decodeNotification(t, patchNotification(e, "memberNP", id, `{"snoozedUntil":null}`)); n.SnoozedUntil != nil {
		t.Errorf("snoozedUntil after null = %s", *n.SnoozedUntil)
	}
	if got := inbox(t, e, "memberNP", ""); len(got) != 1 {
		t.Errorf("inbox after unsnooze = %+v", got)
	}
	// 既読にすると未読だけの一覧から消え、未読に戻すとまた出る。
	if n := decodeNotification(t, patchNotification(e, "memberNP", id, `{"read":true}`)); !n.Read {
		t.Error("read must be true")
	}
	if got := inbox(t, e, "memberNP", "?unreadOnly=true"); len(got) != 0 {
		t.Errorf("unreadOnly after read = %+v", got)
	}
	if got := inbox(t, e, "memberNP", ""); len(got) != 1 || !got[0].Read {
		t.Errorf("inbox after read = %+v", got)
	}
	if n := decodeNotification(t, patchNotification(e, "memberNP", id, `{"read":false}`)); n.Read {
		t.Error("read must be false")
	}
	if got := inbox(t, e, "memberNP", "?unreadOnly=true"); len(got) != 1 {
		t.Errorf("unreadOnly after unread = %+v", got)
	}
}

// スヌーズの期限は今より後で 30 日以内。外れたら 400 で、スヌーズしない。
func TestInbox_SnoozeOutOfRangeIs400(t *testing.T) {
	e := newTaskEnv(t)
	assignMemberNP(t, e, e.pubTask.ID)
	id := inbox(t, e, "memberNP", "")[0].ID
	for _, until := range []time.Time{*e.clock, e.clock.Add(-time.Minute), e.clock.Add(30*24*time.Hour + time.Second)} {
		w := patchNotification(e, "memberNP", id, `{"snoozedUntil":"`+until.Format(time.RFC3339)+`"}`)
		if w.Code != http.StatusBadRequest {
			t.Errorf("until %s: %d %s, want 400", until, w.Code, w.Body.String())
		}
	}
	if got := inbox(t, e, "memberNP", ""); len(got) != 1 || got[0].SnoozedUntil != nil {
		t.Errorf("inbox after rejected snoozes = %+v", got)
	}
	limit := e.clock.Add(30 * 24 * time.Hour).Format(time.RFC3339)
	decodeNotification(t, patchNotification(e, "memberNP", id, `{"snoozedUntil":"`+limit+`"}`))
}

// まとめて既読は、見られる通知(スヌーズ中も含む)だけを既読にし、見られない通知は未読のまま残す。
func TestInbox_ReadAllSkipsInvisible(t *testing.T) {
	e := newTaskEnv(t)
	setPrivParticipant(t, e, http.MethodPut)
	assignMemberNP(t, e, e.privTask.ID)
	assignMemberNP(t, e, e.pubTask.ID)
	if w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner",
		`{"title":"スヌーズする","assignees":[{"kind":"user","id":"`+uuid.UUID(e.memberNP.ID).String()+`"}]}`); w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	got := inbox(t, e, "memberNP", "")
	if len(got) != 3 {
		t.Fatalf("inbox = %+v", got)
	}
	decodeNotification(t, patchNotification(e, "memberNP", got[0].ID, `{"snoozedUntil":"`+e.clock.Add(time.Hour).Format(time.RFC3339)+`"}`))
	setPrivParticipant(t, e, http.MethodDelete)

	if w := request(e.router, http.MethodPost, notificationsPath(e.wsA)+"/read-all", "memberNP", ""); w.Code != http.StatusNoContent {
		t.Fatalf("read-all: %d %s", w.Code, w.Body.String())
	}
	if n := unreadCount(t, e, "memberNP"); n != 0 {
		t.Errorf("unread after read-all = %d, want 0", n)
	}
	if got := inbox(t, e, "memberNP", "?view=snoozed"); len(got) != 1 || !got[0].Read {
		t.Errorf("snoozed after read-all = %+v", got)
	}
	// 見られるようになると、見られなかった間の通知は未読のまま出てくる。
	setPrivParticipant(t, e, http.MethodPut)
	if n := unreadCount(t, e, "memberNP"); n != 1 {
		t.Errorf("unread after rejoin = %d, want 1", n)
	}
	if got := inbox(t, e, "memberNP", "?unreadOnly=true"); len(got) != 1 || got[0].TaskKey != "PRIV-1" {
		t.Errorf("unread after rejoin = %+v", got)
	}
}

// 一覧は新しい順で、before に前の一覧の最後の ID を渡すと、重ならずに続きを引ける。
func TestInbox_PaginatesWithBefore(t *testing.T) {
	e := newTaskEnv(t)
	for i := range 3 {
		w := request(e.router, http.MethodPost, commentsPath(e.wsA, e.pubTask.ID), "memberNP", `{"body":"コメント `+strconv.Itoa(i)+`"}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("comment: %d %s", w.Code, w.Body.String())
		}
	}
	all := inbox(t, e, "owner", "")
	if len(all) != 3 {
		t.Fatalf("inbox = %+v", all)
	}
	for i := 1; i < len(all); i++ {
		if all[i-1].ID <= all[i].ID {
			t.Errorf("not newest first: %s before %s", all[i-1].ID, all[i].ID)
		}
	}
	for _, n := range all {
		if n.Kind != "commented" || n.CommentID == nil {
			t.Errorf("notification = %+v", n)
		}
	}
	first := inbox(t, e, "owner", "?limit=2")
	if len(first) != 2 || first[0].ID != all[0].ID || first[1].ID != all[1].ID {
		t.Fatalf("first page = %+v", first)
	}
	second := inbox(t, e, "owner", "?limit=2&before="+url.QueryEscape(first[1].ID))
	if len(second) != 1 || second[0].ID != all[2].ID {
		t.Errorf("second page = %+v", second)
	}
	if rest := inbox(t, e, "owner", "?before="+all[2].ID); len(rest) != 0 {
		t.Errorf("after the last = %+v", rest)
	}
}

// limit は 1〜100 で、範囲外と不明な view は 400。
func TestInbox_LimitOutOfRangeIs400(t *testing.T) {
	e := newTaskEnv(t)
	for _, q := range []string{"?limit=0", "?limit=101", "?limit=-1", "?view=all", "?view=waiting,inbox", "?before=x"} {
		if w := request(e.router, http.MethodGet, notificationsPath(e.wsA)+q, "memberNP", ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", q, w.Code, w.Body.String())
		}
	}
	for _, q := range []string{"?limit=1", "?limit=100"} {
		inbox(t, e, "memberNP", q)
	}
}

// view=waiting は、まだ返事を待っている質問(agent_question)の通知だけを返す。既読でも返し、スヌーズ中は返さない。
// 返事を受けて再開した run の質問と、ほかの種類の通知は返さない。unreadOnly は未読だけに絞る。
func TestInbox_ViewWaiting(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	repo := db.NewNotificationRepository(e.tx.DB)
	assignMemberNP(t, e, e.pubTask.ID)

	// 質問を投げて確認待ちの run を作り、その質問のコメントを指す agent_question を memberNP に届ける。
	notify := func(c comment.ID) notification.Notification {
		by, err := activity.ByAgent(e.coder.Principal(), e.owner.ID.Principal())
		if err != nil {
			t.Fatal(err)
		}
		n := notification.New(e.wsA, e.memberNP.ID, notification.KindAgentQuestion, e.pubTask.ID, c, true, by, *e.clock)
		if err := repo.Insert(ctx, []notification.Notification{n}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	id := e.queueRun(t, e.pubTask)
	r, err := e.runs.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = r.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	asked := comment.NewID()
	waiting, err := r.WaitForReply(agentrun.ReplyWait{StepSeq: 1, ToolUseID: "toolu_1", CommentID: asked, Since: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Save(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	q := notify(asked)
	notify(comment.NewID()) // 待っていない質問(前の質問)

	got := inbox(t, e, "memberNP", "?view=waiting")
	if len(got) != 1 || got[0].ID != uuid.UUID(q.ID).String() || got[0].Kind != "agent_question" {
		t.Fatalf("waiting = %+v", got)
	}
	if all := inbox(t, e, "memberNP", ""); len(all) != 3 {
		t.Errorf("inbox = %d, want 3 (assigned + 2 questions)", len(all))
	}
	if got := inbox(t, e, "memberNP", "?view=waiting&unreadOnly=true"); len(got) != 1 {
		t.Errorf("waiting unread = %+v", got)
	}
	patchNotification(e, "memberNP", got[0].ID, `{"read":true}`)
	if got := inbox(t, e, "memberNP", "?view=waiting"); len(got) != 1 || !got[0].Read {
		t.Errorf("waiting after read = %+v", got)
	}
	if got := inbox(t, e, "memberNP", "?view=waiting&unreadOnly=true"); len(got) != 0 {
		t.Errorf("waiting unread after read = %+v", got)
	}
	until := e.clock.Add(time.Hour).Format(time.RFC3339)
	patchNotification(e, "memberNP", got[0].ID, `{"snoozedUntil":"`+until+`"}`)
	if got := inbox(t, e, "memberNP", "?view=waiting"); len(got) != 0 {
		t.Errorf("waiting while snoozed = %+v", got)
	}

	// 返事を受けて再開すると、待っている質問ではなくなる。
	resumed, err := waiting.ResumeFromReply(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Save(ctx, resumed); err != nil {
		t.Fatal(err)
	}
	patchNotification(e, "memberNP", got[0].ID, `{"snoozedUntil":null}`)
	if got := inbox(t, e, "memberNP", "?view=waiting"); len(got) != 0 {
		t.Errorf("waiting after resume = %+v", got)
	}
}

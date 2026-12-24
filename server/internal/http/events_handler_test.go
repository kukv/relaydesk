package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// eventsEnv は projectEnv の利用者とプロジェクトに、Broker と SSE の経路を足したもの。
type eventsEnv struct {
	projectEnv
	broker *realtime.Broker
	srv    *httptest.Server
}

// testLongInterval はそのテストで起きてほしくない ping・最長時間の代わりに使う長さ。
const testLongInterval = time.Hour

func newEventsEnv(t *testing.T, ping, maxLifetime time.Duration, opts ...realtime.BrokerOption) eventsEnv {
	t.Helper()
	pe := newProjectEnv(t)
	broker := realtime.NewBroker(opts...)
	deps := pe.deps
	deps.Events = NewEventsHandler(realtime.NewService(broker, pe.workspaces, pe.projects), ping, maxLifetime)
	srv := httptest.NewServer(NewRouter(deps))
	t.Cleanup(srv.Close)
	return eventsEnv{projectEnv: pe, broker: broker, srv: srv}
}

func eventsPath(ws workspace.ID) string { return "/api/workspaces/" + ws.String() + "/events" }

// get は経路を token で開く。不具合で読みが止まってもテストが固まらないよう、リクエストに期限を付ける。
func (e eventsEnv) get(t *testing.T, path, token string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := e.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

// openStream はワークスペース A の SSE を開き、200 とヘッダを確かめてからストリームの読み手を返す。
func (e eventsEnv) openStream(t *testing.T, token string) *bufio.Reader {
	t.Helper()
	res := e.get(t, eventsPath(e.wsA), token)
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("status = %d (%s)", res.StatusCode, b)
	}
	for k, want := range map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-cache",
		"X-Accel-Buffering": "no",
	} {
		if got := res.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	return bufio.NewReader(res.Body)
}

// readFrame は空行までの 1 フレームを返す。
func readFrame(r *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return b.String() + line, err
		}
		if line == "\n" {
			return b.String(), nil
		}
		b.WriteString(line)
	}
}

// readEvent はコメント(ping)を読み飛ばし、次のイベントのフレームを返す。
func readEvent(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	for {
		f, err := readFrame(r)
		if err != nil {
			t.Fatalf("read frame: %q, %v", f, err)
		}
		if !strings.HasPrefix(f, ":") {
			return f
		}
	}
}

// expectEOF はコメントを読み飛ばし、ストリームが閉じられることを確かめる。
func expectEOF(t *testing.T, r *bufio.Reader) {
	t.Helper()
	for {
		f, err := readFrame(r)
		if errors.Is(err, io.EOF) && f == "" {
			return
		}
		if err != nil {
			t.Fatalf("read: %q, %v (want EOF)", f, err)
		}
		if !strings.HasPrefix(f, ":") {
			t.Fatalf("unexpected frame %q (want EOF)", f)
		}
	}
}

func taskFrame(name string, p project.ID, id task.ID) string {
	return "event: " + name + "\ndata: {\"projectId\":\"" + p.String() + "\",\"taskId\":\"" + id.String() + "\"}\n"
}

func (e eventsEnv) publishTask(p project.ID) task.ID {
	id := task.NewID()
	e.broker.Publish(app.TaskChanged{WorkspaceID: e.wsA, ProjectID: p, TaskID: id})
	return id
}

func TestEvents_DeliversPublicProjectTask(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval)
	r := e.openStream(t, "memberPub")

	id := e.publishTask(e.pub.ID)
	if got, want := readEvent(t, r), taskFrame("task.changed", e.pub.ID, id); got != want {
		t.Fatalf("frame = %q, want %q", got, want)
	}
	removed := task.NewID()
	e.broker.Publish(app.TaskRemoved{WorkspaceID: e.wsA, ProjectID: e.pub.ID, TaskID: removed})
	if got, want := readEvent(t, r), taskFrame("task.removed", e.pub.ID, removed); got != want {
		t.Fatalf("frame = %q, want %q", got, want)
	}
	e.broker.Publish(app.ProjectChanged{WorkspaceID: e.wsA, ProjectID: e.pub.ID})
	if got, want := readEvent(t, r), "event: project.changed\ndata: {\"projectId\":\""+e.pub.ID.String()+"\"}\n"; got != want {
		t.Fatalf("frame = %q, want %q", got, want)
	}
}

// 非公開プロジェクトのイベントは、参加者でないメンバーにも参加者でないワークスペース管理者にも書かない。
// 続けて送った公開プロジェクトのイベントが先に届くことで確かめる。
func TestEvents_PrivateProjectNotDeliveredToNonParticipant(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval)
	member := e.openStream(t, "memberNP")
	admin := e.openStream(t, "adminNP")
	participant := e.openStream(t, "teamMember")

	priv := e.publishTask(e.private.ID)
	e.broker.Publish(app.ProjectChanged{WorkspaceID: e.wsA, ProjectID: e.private.ID})
	pub := e.publishTask(e.pub.ID)

	for name, r := range map[string]*bufio.Reader{"memberNP": member, "adminNP": admin} {
		if got, want := readEvent(t, r), taskFrame("task.changed", e.pub.ID, pub); got != want {
			t.Errorf("%s: frame = %q, want %q", name, got, want)
		}
	}
	// 参加チーム経由の参加者には届く。
	if got, want := readEvent(t, participant), taskFrame("task.changed", e.private.ID, priv); got != want {
		t.Errorf("participant: frame = %q, want %q", got, want)
	}
}

// 公開プロジェクトを非公開にした後のイベントは、参加者でない人に書かない。
func TestEvents_StopsAfterProjectMadePrivate(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval)
	ctx := context.Background()
	owner := e.users["owner"].ID
	k, _ := project.NewKey("PUB2")
	pn, _ := project.NewName("PUB2")
	pub2, err := e.projects.Create(ctx, owner, e.wsA, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	r := e.openStream(t, "memberPub")

	before := e.publishTask(e.pub.ID)
	if got, want := readEvent(t, r), taskFrame("task.changed", e.pub.ID, before); got != want {
		t.Fatalf("before: frame = %q, want %q", got, want)
	}
	p := e.pub
	if _, err := e.projects.Update(ctx, owner, e.wsA, p.ID, p.Name, p.Description, p.Period, p.Status, project.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	e.publishTask(e.pub.ID)
	after := e.publishTask(pub2.Project.ID)
	if got, want := readEvent(t, r), taskFrame("task.changed", pub2.Project.ID, after); got != want {
		t.Fatalf("after: frame = %q, want %q", got, want)
	}
}

// 非メンバーと存在しないワークスペースは 404 で、ストリームを開かない。
func TestEvents_NonMemberIs404(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval)
	for name, path := range map[string]string{
		"非メンバー":        eventsPath(e.wsA),
		"存在しないワークスペース": eventsPath(workspace.NewID()),
	} {
		token := "outside"
		if name == "存在しないワークスペース" {
			token = "owner"
		}
		res := e.get(t, path, token)
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusNotFound || !strings.Contains(string(b), `"code":"not_found"`) {
			t.Errorf("%s: %d %s, want 404 not_found", name, res.StatusCode, b)
		}
	}
}

// 本人の membership.revoked を書いてから閉じる。ほかの人の接続は閉じない。
func TestEvents_RevokedClosesStream(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval)
	revoked := e.openStream(t, "memberPub")
	other := e.openStream(t, "owner")

	e.broker.Publish(app.MembershipRevoked{WorkspaceID: e.wsA, Principal: e.users["memberPub"].ID.Principal()})
	if got, want := readEvent(t, revoked), "event: membership.revoked\ndata: {}\n"; got != want {
		t.Fatalf("frame = %q, want %q", got, want)
	}
	expectEOF(t, revoked)

	id := e.publishTask(e.pub.ID)
	if got, want := readEvent(t, other), taskFrame("task.changed", e.pub.ID, id); got != want {
		t.Fatalf("other: frame = %q, want %q", got, want)
	}
}

// membership.revoked を取りこぼしてメンバーでなくなっていたら、次のイベントで閉じる(書かない)。
func TestEvents_ClosesWhenNoLongerMember(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval)
	r := e.openStream(t, "memberPub")
	// テストの workspaces は Recorder に出すので、membership.revoked は Broker に届かない。
	if err := e.workspaces.RemoveMember(context.Background(), e.users["adminNP"].ID, e.wsA, e.users["memberPub"].ID.Principal()); err != nil {
		t.Fatal(err)
	}
	e.publishTask(e.pub.ID)
	expectEOF(t, r)
}

func TestEvents_ClosesAtMaxLifetime(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, 200*time.Millisecond)
	r := e.openStream(t, "owner")
	expectEOF(t, r)
}

func TestEvents_ClosesOnShutdown(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval)
	r := e.openStream(t, "owner")

	start := time.Now()
	e.broker.Shutdown()
	expectEOF(t, r)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("stream ended after %v, want within 1s", d)
	}
}

func TestEvents_SendsPing(t *testing.T) {
	e := newEventsEnv(t, 50*time.Millisecond, testLongInterval)
	r := e.openStream(t, "owner")
	if f, err := readFrame(r); err != nil || f != ": ping\n" {
		t.Fatalf("frame = %q, %v", f, err)
	}
}

// AgentRunChanged は agent_run.changed のフレームで、data は {projectId, taskId, runId}。
func TestEventFrame_AgentRunChanged(t *testing.T) {
	e := app.AgentRunChanged{WorkspaceID: workspace.ID(uuid.New()), ProjectID: project.NewID(), TaskID: task.NewID(), RunID: agentrun.NewID()}
	name, data, err := eventFrame(e)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"projectId":"` + uuid.UUID(e.ProjectID).String() + `","runId":"` + uuid.UUID(e.RunID).String() + `","taskId":"` + uuid.UUID(e.TaskID).String() + `"}`
	if name != "agent_run.changed" || string(b) != want {
		t.Errorf("frame = %s %s, want agent_run.changed %s", name, b, want)
	}
}

// 購読の上限(1 人 2 本)を超えた接続は 429(テキスト)で断り、ストリームを開かない。ほかの人は開ける。
// 開いている接続を閉じると、枠が空いて開き直せる。
func TestEvents_TooManySubscriptionsIs429(t *testing.T) {
	e := newEventsEnv(t, testLongInterval, testLongInterval, realtime.WithLimits(2, 100))
	res1 := e.get(t, eventsPath(e.wsA), "memberPub")
	res2 := e.get(t, eventsPath(e.wsA), "memberPub")
	if res1.StatusCode != http.StatusOK || res2.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, %d, want 200", res1.StatusCode, res2.StatusCode)
	}

	res := e.get(t, eventsPath(e.wsA), "memberPub")
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(b), "too many subscriptions") || res.Header.Get("Retry-After") == "" {
		t.Fatalf("3 本目: %d %s, want 429 too many subscriptions と Retry-After", res.StatusCode, b)
	}
	if got := res.Header.Get("Content-Type"); strings.Contains(got, "text/event-stream") {
		t.Errorf("Content-Type = %q, 断った接続がストリームになっている", got)
	}
	e.openStream(t, "owner")

	// 切れたことをサーバが知るまで少し掛かるので、空くまで待つ。
	_ = res1.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		res := e.get(t, eventsPath(e.wsA), "memberPub")
		if res.StatusCode == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("接続を閉じても枠が空かない: status = %d", res.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 多数の購読へ配信している間も、DB の接続は上限(3 本)を超えない。1 つのイベントを購読ごとに権限で確かめ直す
// (Decide)ので、上限が小さくても、接続を取り合って止まらず、全部の購読に届く。
func TestEvents_FanOutStaysWithinDBConnLimit(t *testing.T) {
	const (
		limit   = 3
		streams = 30
		events  = 5
	)
	e := newEventsEnv(t, testLongInterval, testLongInterval, realtime.WithLimits(streams, streams))
	sqlDB, err := e.gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(limit)
	// dbtest の DB はテスト間で共有するので、上限を元に戻す。
	t.Cleanup(func() { sqlDB.SetMaxOpenConns(0) })

	var peak atomic.Int64
	sample := func() {
		if n := int64(sqlDB.Stats().OpenConnections); n > peak.Load() {
			peak.Store(n)
		}
	}
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			sample()
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	defer func() {
		close(stop)
		<-sampled
		if got := peak.Load(); got > limit {
			t.Errorf("open connections peaked at %d, want <= %d", got, limit)
		}
	}()

	readers := make([]*bufio.Reader, streams)
	for i := range readers {
		readers[i] = e.openStream(t, "memberPub")
	}
	for range events {
		e.publishTask(e.pub.ID)
	}
	var wg sync.WaitGroup
	for _, r := range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range events {
				if f, err := readFrame(r); err != nil || !strings.HasPrefix(f, "event: task.changed") {
					t.Errorf("frame = %q, %v, want task.changed", f, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	sample()
}

package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// fakeIssueTasks は Issue の 2 メソッドだけを差し替える TaskManager。ほかのメソッドは呼ばれない。
type fakeIssueTasks struct {
	TaskManager
	choices   []apptask.IssueChoice
	imported  apptask.TaskView
	err       error
	gotNumber int
	gotRepo   project.WorkRepositoryID
}

func (f *fakeIssueTasks) ListIssues(_ context.Context, _ user.ID, _ workspace.ID, _ project.ID, repo project.WorkRepositoryID) ([]apptask.IssueChoice, error) {
	f.gotRepo = repo
	return f.choices, f.err
}

func (f *fakeIssueTasks) ImportIssue(_ context.Context, _ user.ID, _ workspace.ID, _ project.ID, repo project.WorkRepositoryID, number int) (apptask.TaskView, error) {
	f.gotRepo, f.gotNumber = repo, number
	return f.imported, f.err
}

func newIssueRouter(t *testing.T, f *fakeIssueTasks) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := usertest.NewUsers()
	seedUser(t, repo, "member", "Member", "member@example.com", false)
	svc := appuser.NewService(repo, usertest.Tx{}, nil)
	return NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Tasks: f}),
		Auth: Authenticate(tokenVerifier{}, svc),
		SPA:  testSPA,
	})
}

func issuePaths() (list, imports string, repo uuid.UUID) {
	ws, pid, repo := uuid.New(), uuid.New(), uuid.New()
	base := fmt.Sprintf("/api/workspaces/%s/projects/%s", ws, pid)
	return fmt.Sprintf("%s/work-repositories/%s/issues", base, repo), base + "/issue-imports", repo
}

// 一覧は取り込み済みの印を付け、取り込んだタスクは見られるときだけ importedTaskId・importedTaskKey を返す。
func TestIssueAPI_List(t *testing.T) {
	created := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	tid := task.NewID()
	f := &fakeIssueTasks{choices: []apptask.IssueChoice{
		{Issue: github.IssueObservation{Number: 3, Title: "新規", AuthorLogin: "alice", URL: "https://github.com/o/r/issues/3", CreatedAt: created}},
		{
			Issue:    github.IssueObservation{Number: 2, Title: "見える", AuthorLogin: "bob", URL: "https://github.com/o/r/issues/2", CreatedAt: created},
			Imported: true, Task: tid, Key: task.Key{}, Visible: true,
		},
		{Issue: github.IssueObservation{Number: 1, Title: "見えない", AuthorLogin: "carol", URL: "https://github.com/o/r/issues/1", CreatedAt: created}, Imported: true},
	}}
	list, _, repo := issuePaths()
	w := request(newIssueRouter(t, f), http.MethodGet, list, "member", "")
	mustStatus(t, w, http.StatusOK, "list")
	got := decodeJSON[[]map[string]any](t, w)
	if len(got) != 3 {
		t.Fatalf("list = %+v", got)
	}
	if f.gotRepo.String() != repo.String() {
		t.Errorf("repo = %v, want %v", f.gotRepo, repo)
	}
	if got[0]["number"] != float64(3) || got[0]["author"] != "alice" || got[0]["imported"] != false || got[0]["createdAt"] != "2026-12-01T09:00:00Z" {
		t.Errorf("unimported = %+v", got[0])
	}
	for _, k := range []string{"importedTaskId", "importedTaskKey"} {
		if _, ok := got[0][k]; ok {
			t.Errorf("unimported has %s", k)
		}
	}
	if got[1]["imported"] != true || got[1]["importedTaskId"] != uuid.UUID(tid).String() {
		t.Errorf("visible = %+v", got[1])
	}
	if _, ok := got[1]["importedTaskKey"]; !ok {
		t.Errorf("visible lacks importedTaskKey: %+v", got[1])
	}
	if got[2]["imported"] != true {
		t.Errorf("hidden = %+v", got[2])
	}
	for _, k := range []string{"importedTaskId", "importedTaskKey"} {
		if _, ok := got[2][k]; ok {
			t.Errorf("hidden has %s", k)
		}
	}
}

// 0 件は null でなく [] を返す。
func TestIssueAPI_ListEmpty(t *testing.T) {
	list, _, _ := issuePaths()
	w := request(newIssueRouter(t, &fakeIssueTasks{}), http.MethodGet, list, "member", "")
	mustStatus(t, w, http.StatusOK, "list")
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("body = %s", w.Body.String())
	}
}

// 取り込みは 201 で Task を返し、issue に取り込み元の 3 項目が入る。
func TestIssueAPI_Import(t *testing.T) {
	src, err := task.NewIssueSource(5, "your-org/api", 7, "https://github.com/your-org/api/issues/7")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssueTasks{imported: apptask.TaskView{Task: task.Task{ID: task.NewID(), Issue: src, HasIssue: true}}}
	_, imports, repo := issuePaths()
	body := fmt.Sprintf(`{"workRepositoryId":%q,"issueNumber":7}`, repo)
	w := request(newIssueRouter(t, f), http.MethodPost, imports, "member", body)
	mustStatus(t, w, http.StatusCreated, "import")
	if f.gotNumber != 7 || f.gotRepo.String() != repo.String() {
		t.Errorf("got repo=%v number=%d", f.gotRepo, f.gotNumber)
	}
	got := decodeJSON[struct {
		Issue map[string]any `json:"issue"`
	}](t, w)
	if got.Issue["repositoryFullName"] != "your-org/api" || got.Issue["number"] != float64(7) || got.Issue["url"] != "https://github.com/your-org/api/issues/7" {
		t.Errorf("issue = %+v", got.Issue)
	}
}

// 取り込み元の無いタスクは issue を返さない。
func TestIssueAPI_TaskWithoutIssue(t *testing.T) {
	if api := toAPITask(apptask.TaskView{}); api.Issue != nil {
		t.Errorf("issue = %+v", api.Issue)
	}
}

// エラーは 409(conflict)・400(validation。message はそのまま)。
func TestIssueAPI_ImportErrors(t *testing.T) {
	_, imports, repo := issuePaths()
	body := fmt.Sprintf(`{"workRepositoryId":%q,"issueNumber":7}`, repo)
	w := request(newIssueRouter(t, &fakeIssueTasks{err: fmt.Errorf("%w: issue already imported", domain.ErrConflict)}), http.MethodPost, imports, "member", body)
	mustStatus(t, w, http.StatusConflict, "conflict")
	if errorCode(t, w) != "conflict" {
		t.Errorf("code = %s", w.Body.String())
	}
	w = request(newIssueRouter(t, &fakeIssueTasks{err: fmt.Errorf("%w: issue is not open", domain.ErrValidation)}), http.MethodPost, imports, "member", body)
	mustStatus(t, w, http.StatusBadRequest, "validation")
	if !strings.Contains(w.Body.String(), "issue is not open") {
		t.Errorf("body = %s", w.Body.String())
	}
}

// issueReader はタスクの Service に渡す Issue の読み取り(cmd と同じ配線)。GitHub の Service はタスクの Service を
// 使って作るので、作った後で svc を入れる。
type issueReader struct{ svc *appgithub.Service }

func (r *issueReader) OpenIssues(ctx context.Context, ws workspace.ID, w project.WorkRepository) ([]github.IssueObservation, error) {
	return r.svc.OpenIssues(ctx, ws, w)
}

func (r *issueReader) Issue(ctx context.Context, ws workspace.ID, w project.WorkRepository, number int) (github.IssueObservation, error) {
	return r.svc.Issue(ctx, ws, w, number)
}

var _ apptask.IssueReader = (*issueReader)(nil)

// addWorkRepo はプロジェクト pid に、GitHub のリポジトリ 80(acct-a/x。インストール 8)を API を通さずに登録する。
// actor はプロジェクトのオーナー。
func (e taskEnv) addWorkRepo(t *testing.T, actor user.ID, ws workspace.ID, pid project.ID) project.WorkRepository {
	t.Helper()
	ctx := context.Background()
	ps, err := e.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		t.Fatal(err)
	}
	w, err := project.NewWorkRepository(ps, 80, "acct-a/x", 8, "説明", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.workRepos.Create(ctx, ps, w); err != nil {
		t.Fatal(err)
	}
	return w
}

// seedIssue は GitHub のフェイクに、開いている Issue #3 を置く。
func (e taskEnv) seedIssue() {
	i := github.IssueObservation{Number: 3, Title: "三", AuthorLogin: "alice", URL: githubWebURL + "/acct-a/x/issues/3", Open: true}
	e.githubAPI.IssuesOf = []github.IssueObservation{i}
	e.githubAPI.IssueByNumber = map[int]github.IssueObservation{3: i}
}

// issueRequests は Issue の一覧と取り込みの 2 経路を、本文を正しい形にして並べる。
func issueRequests(ws workspace.ID, pid project.ID, repo project.WorkRepositoryID) []projectReq {
	return []projectReq{
		{http.MethodGet, projectPath(ws, pid) + "/work-repositories/" + repo.String() + "/issues", ""},
		{http.MethodPost, projectPath(ws, pid) + "/issue-imports", fmt.Sprintf(`{"workRepositoryId":%q,"issueNumber":3}`, repo)},
	}
}

// assertIssue404 は、foreign の 2 経路が who から見て、存在しないプロジェクト・作業するリポジトリと同じ 404 になることを確かめる。
func assertIssue404(t *testing.T, e taskEnv, who string, foreign, unknown []projectReq) {
	t.Helper()
	for i, r := range foreign {
		w := request(e.router, r.method, r.path, who, r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s %s: got %d %s, want 404", who, r.method, r.path, w.Code, w.Body.String())
		}
		u := unknown[i]
		if wu := request(e.router, u.method, u.path, who, u.body); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s %s: foreign %d %s vs unknown %d %s", who, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
}

// 別のワークスペースのプロジェクト・作業するリポジトリの ID は、一覧・取り込みのどちらも存在しないものと同じ 404 になり、
// GitHub を読まない(非メンバーから、A のパスに B のプロジェクト、A のプロジェクトに B の作業するリポジトリ)。
func TestIssueAPI_OtherWorkspaceGets404(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	e.seedIssue()
	mine := e.addWorkRepo(t, e.owner.ID, e.wsA, e.pub.ID)
	pubB := e.foreignTask.ProjectID
	foreign := e.addWorkRepo(t, e.adminB.ID, e.wsB, pubB)
	for _, c := range []struct {
		who  string
		ws   workspace.ID
		pid  project.ID
		repo project.WorkRepositoryID
	}{
		{"owner", e.wsB, pubB, foreign.ID},
		{"adminB", e.wsA, e.pub.ID, mine.ID},
		{"memberNP", e.wsA, pubB, foreign.ID},
		{"memberNP", e.wsA, e.pub.ID, foreign.ID},
	} {
		assertIssue404(t, e, c.who, issueRequests(c.ws, c.pid, c.repo), issueRequests(c.ws, project.NewID(), project.NewWorkRepositoryID()))
	}
	if len(e.githubAPI.IssuesRead) != 0 {
		t.Errorf("GitHub reads = %v, want none", e.githubAPI.IssuesRead)
	}

	// 自分のワークスペースのプロジェクトの作業するリポジトリなら読めて、取り込める。
	ok := issueRequests(e.wsA, e.pub.ID, mine.ID)
	w := request(e.router, ok[0].method, ok[0].path, "memberNP", "")
	mustStatus(t, w, http.StatusOK, "list")
	if got := decodeJSON[[]map[string]any](t, w); len(got) != 1 || got[0]["number"] != float64(3) {
		t.Errorf("list = %+v", got)
	}
	mustStatus(t, request(e.router, ok[1].method, ok[1].path, "memberNP", ok[1].body), http.StatusCreated, "import")
}

// 同じワークスペースの別のプロジェクトの作業するリポジトリの ID は、一覧・取り込みのどちらも存在しないものと同じ 404 に
// なり、GitHub を読まない。
func TestIssueAPI_OtherProjectRepoGets404(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	e.seedIssue()
	other := e.addWorkRepo(t, e.owner.ID, e.wsA, e.priv.ID)
	assertIssue404(t, e, "owner", issueRequests(e.wsA, e.pub.ID, other.ID), issueRequests(e.wsA, e.pub.ID, project.NewWorkRepositoryID()))
	if len(e.githubAPI.IssuesRead) != 0 {
		t.Errorf("GitHub reads = %v, want none", e.githubAPI.IssuesRead)
	}

	// 登録したプロジェクトのパスからなら読める。
	ok := issueRequests(e.wsA, e.priv.ID, other.ID)
	mustStatus(t, request(e.router, ok[0].method, ok[0].path, "owner", ""), http.StatusOK, "list")
}

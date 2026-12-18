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

// エラーは 409(conflict)・400(validation。message はそのまま)・不正な入力は 400。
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
	mustStatus(t, request(newIssueRouter(t, &fakeIssueTasks{}), http.MethodPost, imports, "member",
		fmt.Sprintf(`{"workRepositoryId":%q,"issueNumber":0}`, repo)), http.StatusBadRequest, "number 0")
}

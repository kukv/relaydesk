package apptask_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/app/task/tasktest"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// fakeIssues は apptask.IssueReader のフェイク。Issues を GitHub の並び(新しい順)として OpenIssues が返し、Issue は
// 番号で引く(無ければ ErrValidation の unknown issue)。Err があればどちらもそれで失敗する。inTx が真を返す ctx で
// 呼ばれたら calledInTx を立てる。onIssue があれば Issue を読む間に呼ぶ(読んだ後の変化を起こす)。
type fakeIssues struct {
	Issues  []github.IssueObservation
	Err     error
	inTx    func(context.Context) bool
	onIssue func()

	mu         sync.Mutex
	calls      int
	calledInTx bool
}

func (f *fakeIssues) called(ctx context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.inTx != nil && f.inTx(ctx) {
		f.calledInTx = true
	}
}

func (f *fakeIssues) OpenIssues(ctx context.Context, _ workspace.ID, _ project.WorkRepository) ([]github.IssueObservation, error) {
	f.called(ctx)
	if f.Err != nil {
		return nil, f.Err
	}
	return slices.Clone(f.Issues), nil
}

func (f *fakeIssues) Issue(ctx context.Context, _ workspace.ID, _ project.WorkRepository, number int) (github.IssueObservation, error) {
	f.called(ctx)
	if f.onIssue != nil {
		f.onIssue()
	}
	if f.Err != nil {
		return github.IssueObservation{}, f.Err
	}
	i := slices.IndexFunc(f.Issues, func(o github.IssueObservation) bool { return o.Number == number })
	if i < 0 {
		return github.IssueObservation{}, fmt.Errorf("%w: unknown issue", domain.ErrValidation)
	}
	return f.Issues[i], nil
}

// openIssue は your-org/api(登録の名前のまま)で読んだ、開いている Issue。
func openIssue(n int, title, body string) github.IssueObservation {
	return github.IssueObservation{
		RepositoryName: "your-org/api", Number: n, Title: title, Body: body, AuthorLogin: "someone",
		URL: fmt.Sprintf("https://github.com/your-org/api/issues/%d", n), CreatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Open: true,
	}
}

// issueEnv は newEnv に、作業するリポジトリ・Issue の読み取り・Dispatcher のフェイクを足したもの。repo はプロジェクト p
// に登録した GitHub のリポジトリ 555(your-org/api)。
type issueEnv struct {
	env
	svc    *apptask.Service
	works  *tasktest.WorkRepos
	issues *fakeIssues
	disp   *countingDispatcher
	repo   project.WorkRepository
}

func newIssueEnv(t *testing.T) issueEnv {
	t.Helper()
	e := newEnv(t)
	ie := issueEnv{env: e, works: &tasktest.WorkRepos{}, issues: &fakeIssues{inTx: workspacetest.InTx}, disp: &countingDispatcher{}}
	ie.repo = ie.addRepo(e.p.ID, 555, "your-org/api")
	deps := e.deps
	deps.WorkRepos, deps.Issues, deps.Agents = ie.works, ie.issues, ie.disp
	ie.svc = apptask.NewService(deps)
	return ie
}

func (e issueEnv) addRepo(pid project.ID, githubID int64, name string) project.WorkRepository {
	w := project.WorkRepository{ID: project.NewWorkRepositoryID(), ProjectID: pid, GitHubRepositoryID: githubID, FullName: name, InstallationID: 1}
	e.works.Repos = append(e.works.Repos, w)
	return w
}

// addProject は actor がオーナーのプロジェクトを作る。
func (e issueEnv) addProject(t *testing.T, actor user.ID, raw string, v project.Visibility) project.ID {
	t.Helper()
	key, _ := project.NewKey(raw)
	name, _ := project.NewName(raw)
	pv, err := e.projects.Create(context.Background(), actor, e.ws, key, name, project.Description{}, calendar.Period{}, v)
	if err != nil {
		t.Fatal(err)
	}
	return pv.Project.ID
}

// addViewer はワークスペースの閲覧者を足す。
func (e issueEnv) addViewer(t *testing.T) user.ID {
	t.Helper()
	ctx := context.Background()
	s, _ := user.NewAuthSubject("sub-viewer")
	n, _ := user.NewDisplayName("Viewer")
	viewer := user.Register(s, user.Profile{DisplayName: n})
	ws, err := e.wsRepo.FindByIDForUpdate(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: viewer.ID.Principal(), DisplayName: n, Role: access.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if err := e.wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	return viewer.ID
}

// 開いている Issue を取り込むと、Issue のタイトル・本文(メンションは無効化)と取り込み元を持つタスクが、既定の
// ステータスでできる。本文にエージェントや人のメンションがあっても run は立たず、通知の宛先にもならない。GitHub は
// トランザクションの外で読む。
func TestImportIssue(t *testing.T) {
	ctx := context.Background()
	e := newIssueEnv(t)
	raw := "<@agent:" + uuid.NewString() + "> と <@user:" + uuid.UUID(e.admin.ID).String() + "> を見て"
	if len(mention.Parse(raw)) != 2 {
		t.Fatalf("前提: 生の本文のメンション = %v", mention.Parse(raw))
	}
	e.issues.Issues = []github.IssueObservation{openIssue(7, "  ログインできない  ", raw)}

	v, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID, 7)
	if err != nil {
		t.Fatal(err)
	}
	got := v.Task
	if !got.HasIssue || got.Issue.RepositoryID() != 555 || got.Issue.RepositoryName() != "your-org/api" || got.Issue.Number() != 7 ||
		got.Issue.URL() != "https://github.com/your-org/api/issues/7" {
		t.Errorf("issue = %+v (has %v)", got.Issue, got.HasIssue)
	}
	if got.Title.String() != "ログインできない" || got.Body.String() != mention.Escape(raw) || v.Key.String() != "TM-1" || got.HasParent {
		t.Errorf("task = %q / %q / %s", got.Title, got.Body, v.Key)
	}
	set, _ := e.statuses.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	if def := set.DefaultOf(status.CategoryNotStarted); got.StatusID != def.ID {
		t.Errorf("status = %v, want the default %v", got.StatusID, def.ID)
	}
	// 本文は取り込む前に無効化されるので、この確認は「dispatch を呼ばない」と「呼んだがメンションが 0 件」を区別できない
	// (どちらでも 0 回)。確かめているのは、取り込んだ本文のメンションで run が立たないこと。
	if e.disp.n != 0 {
		t.Errorf("Mentioned calls = %d, want 0", e.disp.n)
	}
	if len(e.notes.created) != 1 || len(mention.Parse(e.notes.created[0].Body.String())) != 0 {
		t.Errorf("notifier got %+v, want one task without mentions", e.notes.created)
	}
	if e.issues.calls != 1 || e.issues.calledInTx {
		t.Errorf("GitHub calls = %d (in tx %v), want 1 outside the tx", e.issues.calls, e.issues.calledInTx)
	}

	// 同じ Issue は 2 回取り込めない。
	if _, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID, 7); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second import err = %v, want ErrConflict", err)
	}
}

// 1 未満の番号は、GitHub を読まずに ErrValidation(invalid issue number)。
func TestImportIssue_InvalidNumber(t *testing.T) {
	e := newIssueEnv(t)
	for _, n := range []int{0, -1} {
		_, err := e.svc.ImportIssue(context.Background(), e.owner.ID, e.ws, e.p.ID, e.repo.ID, n)
		if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "invalid issue number") {
			t.Errorf("number %d err = %v, want ErrValidation(invalid issue number)", n, err)
		}
	}
	if e.issues.calls != 0 {
		t.Errorf("GitHub calls = %d, want 0", e.issues.calls)
	}
}

// 登録の後にリポジトリの名前が変わっていれば、取り込み元には登録の名前でなく、読むのに使った今の名前を残す(URL と揃える)。
func TestImportIssue_RenamedRepository(t *testing.T) {
	ctx := context.Background()
	e := newIssueEnv(t)
	o := openIssue(7, "a", "")
	o.RepositoryName, o.URL = "your-org/renamed", "https://github.com/your-org/renamed/issues/7"
	e.issues.Issues = []github.IssueObservation{o}
	v, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Task.Issue; got.RepositoryName() != "your-org/renamed" || got.RepositoryID() != 555 || got.URL() != o.URL {
		t.Errorf("issue = %+v, want the name used for the read", got)
	}
}

// 閉じた Issue・PR・無い Issue は取り込めず(ErrValidation)、タスクはできない。GitHub のエラーは素通しする。
func TestImportIssue_NotImportable(t *testing.T) {
	ctx := context.Background()
	e := newIssueEnv(t)
	closed := openIssue(1, "閉じた", "")
	closed.Open = false
	pr := openIssue(2, "PR", "")
	pr.PullRequest = true
	e.issues.Issues = []github.IssueObservation{closed, pr}
	for _, n := range []int{1, 2, 3} {
		if _, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID, n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("import #%d err = %v, want ErrValidation", n, err)
		}
	}
	denied := fmt.Errorf("%w: github issues permission not granted", domain.ErrValidation)
	e.issues.Err = denied
	if _, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID, 1); !errors.Is(err, denied) {
		t.Errorf("api failure err = %v, want %v", err, denied)
	}
	if _, err := e.svc.ListIssues(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID); !errors.Is(err, denied) {
		t.Errorf("list api failure err = %v, want %v", err, denied)
	}
	list, err := e.svc.ListByProject(ctx, e.owner.ID, e.ws, e.p.ID, apptask.PageRequest{})
	if err != nil || len(list.Items) != 0 {
		t.Errorf("tasks = %+v, %v, want none", list, err)
	}
}

// GitHub を読む間に作業するリポジトリの登録が外されたら、取り込まずに ErrNotFound。
func TestImportIssue_UnregisteredWhileReading(t *testing.T) {
	ctx := context.Background()
	e := newIssueEnv(t)
	e.issues.Issues = []github.IssueObservation{openIssue(7, "a", "")}
	e.issues.onIssue = func() { e.works.Repos = nil }
	if _, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID, 7); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	list, err := e.svc.ListByProject(ctx, e.owner.ID, e.ws, e.p.ID, apptask.PageRequest{})
	if err != nil || len(list.Items) != 0 {
		t.Errorf("tasks = %+v, %v, want none", list, err)
	}
}

// 閲覧者は一覧も取り込みも ErrForbidden、別のプロジェクトの作業するリポジトリは ErrNotFound。どちらも GitHub を読まない。
func TestIssues_Denied(t *testing.T) {
	ctx := context.Background()
	e := newIssueEnv(t)
	e.issues.Issues = []github.IssueObservation{openIssue(7, "a", "")}
	viewer := e.addViewer(t)
	if _, err := e.svc.ListIssues(ctx, viewer, e.ws, e.p.ID, e.repo.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer list err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.ImportIssue(ctx, viewer, e.ws, e.p.ID, e.repo.ID, 7); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer import err = %v, want ErrForbidden", err)
	}
	other := e.addRepo(e.addProject(t, e.owner.ID, "OT", project.VisibilityPublic), 555, "your-org/api")
	if _, err := e.svc.ListIssues(ctx, e.owner.ID, e.ws, e.p.ID, other.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project's repo list err = %v, want ErrNotFound", err)
	}
	if _, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, other.ID, 7); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project's repo import err = %v, want ErrNotFound", err)
	}
	if e.issues.calls != 0 {
		t.Errorf("GitHub calls = %d, want 0", e.issues.calls)
	}
}

// ListIssues は GitHub の並びのまま返し、同じ GitHub のリポジトリから取り込み済みの Issue に印を付ける。行為者が
// 見られないプロジェクトに取り込んだものは、取り込み済みとだけ分かり、タスクとキーはゼロ値。別のリポジトリの同じ番号は
// 取り込み済みにしない。
func TestListIssues(t *testing.T) {
	ctx := context.Background()
	e := newIssueEnv(t)
	e.issues.Issues = []github.IssueObservation{openIssue(9, "九", ""), openIssue(7, "七", ""), openIssue(3, "三", "")}
	mine, err := e.svc.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID, 7)
	if err != nil {
		t.Fatal(err)
	}
	// owner(member)が見られない、admin の非公開プロジェクトに、同じリポジトリの #3 と別のリポジトリの #9 を取り込む。
	hidden := e.addProject(t, e.admin.ID, "HD", project.VisibilityPrivate)
	if _, err := e.svc.ImportIssue(ctx, e.admin.ID, e.ws, hidden, e.addRepo(hidden, 555, "your-org/api").ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ImportIssue(ctx, e.admin.ID, e.ws, hidden, e.addRepo(hidden, 777, "your-org/web").ID, 9); err != nil {
		t.Fatal(err)
	}

	got, err := e.svc.ListIssues(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []apptask.IssueChoice{
		{Issue: e.issues.Issues[0]},
		{Issue: e.issues.Issues[1], Imported: true, Task: mine.Task.ID, Key: mine.Key, Visible: true},
		{Issue: e.issues.Issues[2], Imported: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// 開いている Issue が無ければ空のスライス。
	e.issues.Issues = nil
	if got, err := e.svc.ListIssues(ctx, e.owner.ID, e.ws, e.p.ID, e.repo.ID); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty = %#v, %v", got, err)
	}
}

var _ apptask.IssueReader = (*fakeIssues)(nil)

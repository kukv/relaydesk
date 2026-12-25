package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// recordingSandbox は Ensure のイメージと Exec・Fetch のコマンドを記録する作業場所。Fetch の結果は fetched。Exec の結果は handle が決める
// (nil なら終了コード 0 で出力なし)。
type recordingSandbox struct {
	appagentrun.Sandbox
	ensured []string
	cmds    []appagentrun.ExecCommand
	fetches []appagentrun.FetchCommand
	handle  func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error)
	fetched appagentrun.ExecResult
}

// cloneArgs は写しから fullName を clone するコマンド。
func cloneArgs(fullName string) []string {
	url := "https://github.com/" + fullName + ".git"
	return []string{"env", "GIT_LFS_SKIP_SMUDGE=1", "git", "-c", "url./fetched/" + fullName + ".git.insteadOf=" + url, "clone", "--", url, "/workspace/" + fullName}
}

func (s *recordingSandbox) Ensure(_ context.Context, _ agentrun.ID, image string) error {
	s.ensured = append(s.ensured, image)
	return nil
}

func (s *recordingSandbox) Exec(_ context.Context, _ agentrun.ID, cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
	s.cmds = append(s.cmds, cmd)
	if s.handle == nil {
		return appagentrun.ExecResult{}, nil
	}
	return s.handle(cmd)
}

func (s *recordingSandbox) Fetch(_ context.Context, _ agentrun.ID, cmd appagentrun.FetchCommand) (appagentrun.ExecResult, error) {
	s.fetches = append(s.fetches, cmd)
	return s.fetched, nil
}

// isGitDirCheck は clone 済みかを確かめるコマンドか。
func isGitDirCheck(cmd appagentrun.ExecCommand) bool {
	return len(cmd.Args) > 0 && cmd.Args[0] == "test"
}

// fakeGitHubAPI は Repo と ScopedToken だけを持つ GitHub の API。
type fakeGitHubAPI struct {
	appgithub.API
	repos  map[string]github.RepoInfo
	token  string
	scopes []github.TokenScope
}

func (f *fakeGitHubAPI) APIForWorkspace(context.Context, workspace.ID) (appgithub.API, error) {
	return f, nil
}

func (f *fakeGitHubAPI) ReviewAppsForWorkspace(context.Context, workspace.ID) ([]github.ReviewApp, error) {
	return []github.ReviewApp{}, nil
}

func (f *fakeGitHubAPI) ReviewerForRepository(context.Context, workspace.ID, int64) (appgithub.API, int64, error) {
	return nil, 0, domain.ErrNotFound
}

func (f *fakeGitHubAPI) AppBots(context.Context, workspace.ID, int64) (int64, int64, error) {
	return 0, 0, domain.ErrNotFound
}

func (f *fakeGitHubAPI) ReviewerBot(context.Context, workspace.ID, int64) (int64, error) {
	return 0, nil
}

func (f *fakeGitHubAPI) Repo(_ context.Context, _ int64, fullName string) (github.RepoInfo, error) {
	info, ok := f.repos[fullName]
	if !ok {
		return github.RepoInfo{}, domain.ErrNotFound
	}
	return info, nil
}

func (f *fakeGitHubAPI) ScopedToken(_ context.Context, _ int64, scope github.TokenScope) (string, time.Time, error) {
	f.scopes = append(f.scopes, scope)
	return f.token, time.Now().Add(time.Hour), nil
}

type fakeWorkRepos []project.WorkRepository

func (f fakeWorkRepos) WorkRepositoriesFor(context.Context, workspace.ID, project.ID) ([]project.WorkRepository, error) {
	return f, nil
}

func (f fakeWorkRepos) Relink(_ context.Context, _ workspace.ID, w project.WorkRepository) (project.WorkRepository, error) {
	return w, nil
}

func (fakeWorkRepos) RepositoryUsableBy(context.Context, user.ID, workspace.ID, int64) (bool, error) {
	return true, nil
}

// hiddenRepos は、repo の ID が hidden にあるリポジトリを、依頼者が見られないプロジェクトにだけ登録があるものとして扱う
// (RepositoryUsableBy が false)。誰のために確かめたかを askedFor に残す。
type hiddenRepos struct {
	fakeWorkRepos
	hidden   []int64
	askedFor []user.ID
}

func (f *hiddenRepos) RepositoryUsableBy(_ context.Context, actor user.ID, _ workspace.ID, repo int64) (bool, error) {
	f.askedFor = append(f.askedFor, actor)
	return !slices.Contains(f.hidden, repo), nil
}

// bindRuns は FindForUpdate・Save だけを持つ run の Repository(1 つの run を持つ)。
type bindRuns struct {
	appagentrun.Repository
	run   agentrun.Run
	saved []agentrun.Run
}

func (f *bindRuns) FindForUpdate(context.Context, agentrun.ID) (agentrun.Run, error) {
	return f.run, nil
}

func (f *bindRuns) Save(_ context.Context, r agentrun.Run) error {
	f.run = r
	f.saved = append(f.saved, r)
	return nil
}

type directTx struct{}

func (directTx) InTx(ctx context.Context, fn func(ctx context.Context) error) error { return fn(ctx) }

const (
	defaultImage = "registry.invalid/sandbox:default"
	repoImage    = "registry.invalid/sandbox:custom"
	readToken    = "ghs_readtoken123"
)

// sandboxFixture は作業場所の道具のテストの世界。インストール 42 の acme/api(イメージあり)と acme/web(イメージなし)
// を登録している。
type sandboxFixture struct {
	run      agentrun.Run
	sandbox  *recordingSandbox
	github   *fakeGitHubAPI
	runs     *bindRuns
	prs      *prReader
	resolver *prResolver
	tools    *appagentrun.Tools
}

func newSandboxFixture(t *testing.T) *sandboxFixture {
	t.Helper()
	f := &sandboxFixture{
		run:     agentrun.Run{ID: agentrun.NewID(), WorkspaceID: workspace.ID(uuid.New()), ProjectID: project.NewID()},
		sandbox: &recordingSandbox{},
		github: &fakeGitHubAPI{token: readToken, repos: map[string]github.RepoInfo{
			"acme/api": {ID: 101, FullName: "acme/api", DefaultBranch: "main"},
			"acme/web": {ID: 102, FullName: "acme/web", DefaultBranch: "main"},
		}},
		prs:      &prReader{views: []appgithub.PullRequestView{}},
		resolver: &prResolver{},
	}
	f.runs = &bindRuns{run: f.run}
	repos := fakeWorkRepos{
		{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42, Description: "API サーバ", SandboxImage: repoImage},
		{GitHubRepositoryID: 102, FullName: "acme/web", InstallationID: 42, Description: "画面"},
	}
	f.tools = appagentrun.NewTools(appagentrun.ToolsDeps{
		Sandbox: f.sandbox, GitHub: f.github, WorkRepos: repos, Runs: f.runs, DefaultImage: defaultImage, Tx: directTx{},
		PullRequests: f.prs, Repos: f.resolver,
	})
	return f
}

func (f *sandboxFixture) call(name, input string) (agentrun.ToolResult, error) {
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_1", Name: name, Input: json.RawMessage(input)})
}

// failsAsTool は道具の結果が is_error か、Executor が is_error にするドメインエラーかを返す。
func failsAsTool(res agentrun.ToolResult, err error) bool {
	if err != nil {
		return errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrNotFound)
	}
	return res.IsError
}

func TestSandboxTools_SpecsAppendedInOrder(t *testing.T) {
	f := newSandboxFixture(t)
	var names []string
	for _, s := range f.tools.Specs() {
		names = append(names, s.Name)
		if s.InputSchema["type"] != "object" || s.InputSchema["additionalProperties"] != false || s.Description == "" {
			t.Errorf("%s の定義: %+v", s.Name, s)
		}
	}
	want := []string{
		"read_task", "post_comment", "update_task", "ask_question", "propose_subtasks",
		"list_repositories", "clone_repository", "run_command", "read_file", "write_file", "replace_in_file", "list_files",
		"push_branch", "create_pull_request", "list_pull_requests", "read_pull_request", "read_job_log", "checkout_pull_request",
		"wait_for_ci", "submit_review",
	}
	if !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if f.tools.External("list_repositories") || !f.tools.External("clone_repository") || !f.tools.External("run_command") ||
		f.tools.External("list_pull_requests") || !f.tools.External("read_pull_request") || !f.tools.External("read_job_log") ||
		!f.tools.External("checkout_pull_request") || !f.tools.External("wait_for_ci") {
		t.Error("External の分け方が違う")
	}
}

func TestListRepositories(t *testing.T) {
	f := newSandboxFixture(t)
	res, err := f.call("list_repositories", `{}`)
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	want := `[{"fullName":"acme/api","description":"API サーバ"},{"fullName":"acme/web","description":"画面"}]`
	if res.Content != want {
		t.Errorf("content = %s", res.Content)
	}
	if len(f.sandbox.ensured) != 0 || len(f.sandbox.cmds) != 0 {
		t.Error("一覧で作業場所を使った")
	}
}

func TestClone_RejectsUnregisteredRepository(t *testing.T) {
	f := newSandboxFixture(t)
	f.github.repos["acme/secret"] = github.RepoInfo{ID: 999, FullName: "acme/secret"}
	res, err := f.call("clone_repository", `{"repository":"acme/secret"}`)
	if !failsAsTool(res, err) {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.sandbox.ensured) != 0 || len(f.sandbox.cmds) != 0 || len(f.github.scopes) != 0 || len(f.runs.saved) != 0 {
		t.Error("登録されていないリポジトリで作業を始めた")
	}
}

// 登録していない、紐づいた PR のリポジトリも、ワークスペースの App のインストールから引いて既定のイメージで clone できる。
// 登録も紐づけもないリポジトリは今までどおり断る。
func TestClone_LinkedRepo(t *testing.T) {
	f := newSandboxFixture(t)
	f.github.repos["acme/deps"] = github.RepoInfo{ID: 301, FullName: "acme/deps", DefaultBranch: "main"}
	f.github.repos["acme/secret"] = github.RepoInfo{ID: 999, FullName: "acme/secret", DefaultBranch: "main"}
	f.prs.views = []appgithub.PullRequestView{linkedPR(301, "acme/deps", 3, "d1")}
	f.resolver.choices = []appgithub.RepositoryChoice{
		{ID: 301, FullName: "acme/deps", InstallationID: 42}, {ID: 999, FullName: "acme/secret", InstallationID: 42},
	}
	f.sandbox.handle = func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		if isGitDirCheck(cmd) {
			return appagentrun.ExecResult{ExitCode: 1}, nil
		}
		return appagentrun.ExecResult{}, nil
	}

	res, err := f.call("clone_repository", `{"repository":"acme/deps"}`)

	mustSucceed(t, res, err)
	clone := f.sandbox.cmds[len(f.sandbox.cmds)-1]
	if want := cloneArgs("acme/deps"); !slices.Equal(clone.Args, want) {
		t.Errorf("args = %v, want %v", clone.Args, want)
	}
	if !slices.Equal(f.sandbox.ensured, []string{defaultImage}) || f.runs.run.InstallationID != 42 {
		t.Errorf("ensured = %v, installation = %d", f.sandbox.ensured, f.runs.run.InstallationID)
	}
	if len(f.github.scopes) != 1 || !slices.Equal(f.github.scopes[0].RepositoryIDs, []int64{301}) || f.github.scopes[0].Write {
		t.Errorf("scopes = %+v", f.github.scopes)
	}

	cmds := len(f.sandbox.cmds)
	res, err = f.call("clone_repository", `{"repository":"acme/secret"}`)
	if !failsAsTool(res, err) || len(f.sandbox.cmds) != cmds {
		t.Errorf("登録も紐づけもないリポジトリを clone した: res = %+v, err = %v", res, err)
	}
}

// 紐づいた PR のリポジトリが、依頼者の見られないプロジェクトにだけ登録されているとき(タスクを移して、依頼者が元の
// プロジェクトから外れた)は、clone しない。断る文は、紐づいていないリポジトリと同じで、登録があることを明かさない。
func TestClone_LinkedRepoHiddenFromRequester(t *testing.T) {
	f := newSandboxFixture(t)
	requester := user.ID(uuid.New())
	f.run.Requester = requester
	hidden := &hiddenRepos{hidden: []int64{301}}
	f.github.repos["acme/deps"] = github.RepoInfo{ID: 301, FullName: "acme/deps", DefaultBranch: "main"}
	f.github.repos["acme/secret"] = github.RepoInfo{ID: 999, FullName: "acme/secret", DefaultBranch: "main"}
	f.prs.views = []appgithub.PullRequestView{linkedPR(301, "acme/deps", 3, "d1")}
	f.resolver.choices = []appgithub.RepositoryChoice{
		{ID: 301, FullName: "acme/deps", InstallationID: 42}, {ID: 999, FullName: "acme/secret", InstallationID: 42},
	}
	f.tools = appagentrun.NewTools(appagentrun.ToolsDeps{
		Sandbox: f.sandbox, GitHub: f.github, WorkRepos: hidden, Runs: f.runs, DefaultImage: defaultImage, Tx: directTx{},
		PullRequests: f.prs, Repos: f.resolver,
	})

	hiddenRes, hiddenErr := f.call("clone_repository", `{"repository":"acme/deps"}`)
	unlinkedRes, unlinkedErr := f.call("clone_repository", `{"repository":"acme/secret"}`)

	if !failsAsTool(hiddenRes, hiddenErr) || !failsAsTool(unlinkedRes, unlinkedErr) {
		t.Fatalf("hidden = %+v, %v; unlinked = %+v, %v", hiddenRes, hiddenErr, unlinkedRes, unlinkedErr)
	}
	if len(f.sandbox.ensured) != 0 || len(f.sandbox.cmds) != 0 || len(f.github.scopes) != 0 || len(f.runs.saved) != 0 {
		t.Error("依頼者が見られないリポジトリで作業を始めた")
	}
	if !slices.Equal(hidden.askedFor, []user.ID{requester}) {
		t.Errorf("askedFor = %v, want the run's requester once", hidden.askedFor)
	}
	// 文は、リポジトリの名前を除いて、紐づいていないときと同じ。
	msg := func(res agentrun.ToolResult, err error, name string) string {
		if err != nil {
			return strings.ReplaceAll(err.Error(), name, "<repo>")
		}
		return strings.ReplaceAll(res.Content, name, "<repo>")
	}
	if a, b := msg(hiddenRes, hiddenErr, "acme/deps"), msg(unlinkedRes, unlinkedErr, "acme/secret"); a != b {
		t.Errorf("断る文が違う(登録を明かすおそれがある):\n hidden   = %s\n unlinked = %s", a, b)
	}
}

func TestClone_OtherInstallationIsError(t *testing.T) {
	f := newSandboxFixture(t)
	f.runs.run.InstallationID = 7
	_, err := f.call("clone_repository", `{"repository":"acme/api"}`)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
	if len(f.sandbox.ensured) != 0 || len(f.sandbox.cmds) != 0 || len(f.github.scopes) != 0 || len(f.runs.saved) != 0 {
		t.Error("別のインストールのリポジトリで作業を始めた")
	}
}

func TestClone_BindsInstallation(t *testing.T) {
	f := newSandboxFixture(t)
	if _, err := f.call("clone_repository", `{"repository":"acme/api"}`); err != nil {
		t.Fatal(err)
	}
	if f.runs.run.InstallationID != 42 {
		t.Errorf("installation = %d, want 42", f.runs.run.InstallationID)
	}
}

func TestClone_UsesRepoImageOrDefault(t *testing.T) {
	f := newSandboxFixture(t)
	if _, err := f.call("clone_repository", `{"repository":"acme/api"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call("clone_repository", `{"repository":"acme/web"}`); err != nil {
		t.Fatal(err)
	}
	if want := []string{repoImage, defaultImage}; !slices.Equal(f.sandbox.ensured, want) {
		t.Errorf("ensured = %v, want %v", f.sandbox.ensured, want)
	}
}

func TestClone_TokenOnlyInFetchSecrets(t *testing.T) {
	f := newSandboxFixture(t)
	f.sandbox.handle = func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		if isGitDirCheck(cmd) {
			return appagentrun.ExecResult{ExitCode: 1}, nil
		}
		return appagentrun.ExecResult{}, nil
	}
	res, err := f.call("clone_repository", `{"repository":"acme/api"}`)
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if want := []github.TokenScope{{RepositoryIDs: []int64{101}}}; len(f.github.scopes) != 1 || !slices.Equal(f.github.scopes[0].RepositoryIDs, want[0].RepositoryIDs) || f.github.scopes[0].Write {
		t.Errorf("scopes = %+v", f.github.scopes)
	}
	clone := f.sandbox.cmds[len(f.sandbox.cmds)-1]
	if want := cloneArgs("acme/api"); !slices.Equal(clone.Args, want) {
		t.Errorf("args = %v, want %v", clone.Args, want)
	}
	for _, c := range f.sandbox.cmds {
		if strings.Contains(strings.Join(c.Args, " "), readToken) || strings.Contains(string(c.Stdin), readToken) {
			t.Errorf("トークンがエージェントのコンテナに渡った: %+v", c)
		}
	}
	if len(f.sandbox.fetches) != 1 {
		t.Fatalf("fetches = %d, want 1", len(f.sandbox.fetches))
	}
	fetch := f.sandbox.fetches[0]
	if want := []string{"/fetched/acme/api.git", "https://github.com/acme/api.git"}; !slices.Equal(fetch.Args[len(fetch.Args)-2:], want) {
		t.Errorf("fetch args = %v, want ... %v", fetch.Args, want)
	}
	if strings.Contains(strings.Join(fetch.Args, " "), readToken) {
		t.Error("トークンが取得のコマンドの引数にある")
	}
	// Basic 認証のヘッダーの値は base64("x-access-token:" + token)。
	wantSecrets := map[string]string{
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0": "Authorization: Basic eC1hY2Nlc3MtdG9rZW46Z2hzX3JlYWR0b2tlbjEyMw==",
	}
	if len(fetch.Secrets) != len(wantSecrets) {
		t.Fatalf("secrets = %v", fetch.Secrets)
	}
	for k, v := range wantSecrets {
		if fetch.Secrets[k] != v {
			t.Errorf("secrets[%s] = %q, want %q", k, fetch.Secrets[k], v)
		}
	}
	if res.Summary != "acme/api を clone した" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestClone_EnsuresEveryTimeAndSkipsWhenGitDirExists(t *testing.T) {
	f := newSandboxFixture(t)
	cloned := false
	f.sandbox.handle = func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		if isGitDirCheck(cmd) {
			if !slices.Equal(cmd.Args, []string{"test", "-d", "/workspace/acme/api/.git"}) {
				t.Errorf("check args = %v", cmd.Args)
			}
			if cloned {
				return appagentrun.ExecResult{}, nil
			}
			return appagentrun.ExecResult{ExitCode: 1}, nil
		}
		cloned = true
		return appagentrun.ExecResult{}, nil
	}
	if _, err := f.call("clone_repository", `{"repository":"acme/api"}`); err != nil {
		t.Fatal(err)
	}
	res, err := f.call("clone_repository", `{"repository":"acme/api"}`)
	if err != nil || res.IsError || !strings.Contains(res.Content, "clone 済み") || res.Summary != "acme/api が clone 済みであることを確かめた" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.sandbox.ensured) != 2 {
		t.Errorf("Ensure を %d 回呼んだ、want 2", len(f.sandbox.ensured))
	}
	// 2 回目はトークンを取らず clone もしない(確かめのコマンドだけ)。
	if len(f.github.scopes) != 1 || len(f.sandbox.cmds) != 3 {
		t.Errorf("scopes = %d, cmds = %d", len(f.github.scopes), len(f.sandbox.cmds))
	}
}

// GitHub から写しへの取得に失敗したら、作業場所に clone せずに is_error にする。
func TestClone_FailedFetchIsToolError(t *testing.T) {
	f := newSandboxFixture(t)
	f.sandbox.handle = func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{ExitCode: 1}, nil
	}
	f.sandbox.fetched = appagentrun.ExecResult{ExitCode: 128, Stderr: []byte("fatal: unable to access\n")}

	res, err := f.call("clone_repository", `{"repository":"acme/api"}`)

	if err != nil || !res.IsError || !strings.Contains(res.Content, "unable to access") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.sandbox.cmds) != 1 {
		t.Errorf("取得に失敗した後に作業場所を動かした: %+v", f.sandbox.cmds)
	}
}

func TestClone_FailedCloneIsToolError(t *testing.T) {
	f := newSandboxFixture(t)
	f.sandbox.handle = func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{ExitCode: 128, Stderr: []byte("fatal: repository not found")}, nil
	}
	res, err := f.call("clone_repository", `{"repository":"acme/api"}`)
	if err != nil || !res.IsError || !strings.Contains(res.Content, "repository not found") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

// 作業場所が消えた失敗は、Executor が数えられるようにそのまま返す。
func TestSandboxTools_SandboxGonePropagates(t *testing.T) {
	f := newSandboxFixture(t)
	f.sandbox.handle = func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{}, appagentrun.ErrSandboxGone
	}
	if _, err := f.call("run_command", `{"command":"ls"}`); !errors.Is(err, appagentrun.ErrSandboxGone) {
		t.Fatalf("err = %v, want ErrSandboxGone", err)
	}
}

func TestRunCommand_ReturnsExitCodeAndOutput(t *testing.T) {
	f := newSandboxFixture(t)
	f.sandbox.handle = func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{ExitCode: 2, Stdout: []byte("ok\n"), Stderr: []byte("warn\n")}, nil
	}
	res, err := f.call("run_command", `{"command":"go test ./...","workdir":"api"}`)
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	cmd := f.sandbox.cmds[0]
	// コマンドと workdir はシェルの文に埋めず、引数で渡す。
	if len(cmd.Args) != 6 || cmd.Args[4] != "/workspace/api" || cmd.Args[5] != "go test ./..." || strings.Contains(cmd.Args[2], "go test") {
		t.Errorf("args = %q", cmd.Args)
	}
	if cmd.Timeout != 10*time.Minute {
		t.Errorf("timeout = %v, want 10m", cmd.Timeout)
	}
	for _, s := range []string{"終了コード: 2", "ok", "warn"} {
		if !strings.Contains(res.Content, s) {
			t.Errorf("content に %q が無い: %s", s, res.Content)
		}
	}
	if res.Summary != "コマンド `go test ./...` を実行した(終了コード 2)" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestRunCommand_TruncatesOutputTail(t *testing.T) {
	f := newSandboxFixture(t)
	out := strings.Repeat("あ", 40_000) + "END"
	f.sandbox.handle = func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{Stdout: []byte(out)}, nil
	}
	long := strings.Repeat("x", 100)
	res, err := f.call("run_command", `{"command":"`+long+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "END") || strings.Count(res.Content, "あ") != 30_000-3 {
		t.Errorf("末尾 30000 文字になっていない: あ が %d 個", strings.Count(res.Content, "あ"))
	}
	if !strings.Contains(res.Summary, "`"+strings.Repeat("x", 60)+"`") {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestRunCommand_TimeoutCapped(t *testing.T) {
	f := newSandboxFixture(t)
	if _, err := f.call("run_command", `{"command":"sleep 1","timeoutSeconds":3600}`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call("run_command", `{"command":"sleep 1","timeoutSeconds":60}`); err != nil {
		t.Fatal(err)
	}
	// 秒を時間に直すとあふれる大きさでも、負にならずに上限になる。
	if _, err := f.call("run_command", `{"command":"sleep 1","timeoutSeconds":4611686018427387904}`); err != nil {
		t.Fatal(err)
	}
	got := []time.Duration{f.sandbox.cmds[0].Timeout, f.sandbox.cmds[1].Timeout, f.sandbox.cmds[2].Timeout}
	if !slices.Equal(got, []time.Duration{30 * time.Minute, time.Minute, 30 * time.Minute}) {
		t.Errorf("timeouts = %v", got)
	}
}

func TestPathOutsideWorkspaceIsError(t *testing.T) {
	cases := []struct{ tool, input string }{
		{"read_file", `{"path":"../etc/passwd"}`},
		{"read_file", `{"path":"/etc/passwd"}`},
		{"read_file", `{"path":"api/../../etc/passwd"}`},
		{"read_file", `{"path":"/workspace-other/x"}`},
		{"write_file", `{"path":"/etc/passwd","content":"x"}`},
		{"replace_in_file", `{"path":"../etc/passwd","old":"a","new":"b"}`},
		{"list_files", `{"path":"/"}`},
		{"run_command", `{"command":"ls","workdir":"/etc"}`},
	}
	for _, c := range cases {
		f := newSandboxFixture(t)
		res, err := f.call(c.tool, c.input)
		if err != nil || !res.IsError {
			t.Errorf("%s %s: res = %+v, err = %v", c.tool, c.input, res, err)
		}
		if len(f.sandbox.cmds) != 0 {
			t.Errorf("%s %s: コマンドを動かした", c.tool, c.input)
		}
	}
}

func TestReadFile_PassesPathAndRangeAsArgs(t *testing.T) {
	f := newSandboxFixture(t)
	f.sandbox.handle = func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{Stdout: []byte("package main\n")}, nil
	}
	res, err := f.call("read_file", `{"path":"api/main.go","offset":10,"limit":5}`)
	if err != nil || res.IsError || res.Content != "package main\n" || res.Summary != "/workspace/api/main.go を読んだ" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	args := f.sandbox.cmds[0].Args
	if got := args[len(args)-3:]; !slices.Equal(got, []string{"/workspace/api/main.go", "10", "5"}) || strings.Contains(args[2], "main.go") {
		t.Errorf("args = %q", args)
	}
}

func TestWriteFile_ContentOnStdin(t *testing.T) {
	f := newSandboxFixture(t)
	res, err := f.call("write_file", `{"path":"/workspace/api/a.txt","content":"hello"}`)
	if err != nil || res.IsError || res.Summary != "/workspace/api/a.txt を書いた" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	cmd := f.sandbox.cmds[0]
	if string(cmd.Stdin) != "hello" || cmd.Args[len(cmd.Args)-1] != "/workspace/api/a.txt" || strings.Contains(cmd.Args[2], "a.txt") {
		t.Errorf("cmd = %+v", cmd)
	}
}

func TestReplaceInFile_RequiresExactlyOneMatch(t *testing.T) {
	cases := []struct {
		name, file string
		ok         bool
	}{
		{"1 回", "a foo b", true},
		{"0 回", "a bar b", false},
		{"2 回", "foo foo", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSandboxFixture(t)
			var written []byte
			f.sandbox.handle = func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
				if cmd.Stdin != nil {
					written = cmd.Stdin
					return appagentrun.ExecResult{}, nil
				}
				return appagentrun.ExecResult{Stdout: []byte("7\n" + c.file)}, nil
			}
			res, err := f.call("replace_in_file", `{"path":"api/x.go","old":"foo","new":"baz"}`)
			if err != nil {
				t.Fatal(err)
			}
			if c.ok {
				if res.IsError || string(written) != "a baz b" || res.Summary != "/workspace/api/x.go を置き換えた" {
					t.Errorf("res = %+v, written = %q", res, written)
				}
				return
			}
			if !res.IsError || written != nil {
				t.Errorf("res = %+v, written = %q", res, written)
			}
		})
	}
}

// 作業場所の出力は末尾だけしか持たないので、大きさと読めた中身が合わなければ書き戻さない(切れた中身で上書きしない)。
func TestReplaceInFile_RefusesTruncatedRead(t *testing.T) {
	f := newSandboxFixture(t)
	var wrote bool
	f.sandbox.handle = func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		if cmd.Stdin != nil {
			wrote = true
			return appagentrun.ExecResult{}, nil
		}
		return appagentrun.ExecResult{Stdout: []byte("5000000\nfoo and more")}, nil
	}
	res, err := f.call("replace_in_file", `{"path":"api/x.go","old":"foo","new":"baz"}`)
	if err != nil || !res.IsError || wrote {
		t.Fatalf("res = %+v, err = %v, wrote = %v", res, err, wrote)
	}
}

// 作業場所が無い run では作業場所の道具を渡さない。
func TestSandboxTools_AbsentWithoutSandbox(t *testing.T) {
	tools := appagentrun.NewTools(appagentrun.ToolsDeps{})
	if len(tools.Specs()) != 5 || tools.External("run_command") {
		t.Error("作業場所が無いのに作業場所の道具がある")
	}
	res, err := tools.Run(context.Background(), agentrun.Run{}, appagentrun.ToolCall{Name: "run_command", Input: json.RawMessage(`{"command":"ls"}`)})
	if err != nil || !res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

// 名前が同じで owner の違うリポジトリは、別のディレクトリに clone する(片方を clone 済みと取り違えない)。
func TestClone_SameNameDifferentOwnerUsesSeparateDirs(t *testing.T) {
	f := newSandboxFixture(t)
	f.github.repos["other/api"] = github.RepoInfo{ID: 201, FullName: "other/api", DefaultBranch: "main"}
	f.tools = appagentrun.NewTools(appagentrun.ToolsDeps{
		Sandbox: f.sandbox, GitHub: f.github, Runs: f.runs, DefaultImage: defaultImage, Tx: directTx{},
		WorkRepos: fakeWorkRepos{
			{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42},
			{GitHubRepositoryID: 201, FullName: "other/api", InstallationID: 42},
		},
	})
	cloned := map[string]bool{}
	f.sandbox.handle = func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		if isGitDirCheck(cmd) {
			if cloned[strings.TrimSuffix(cmd.Args[2], "/.git")] {
				return appagentrun.ExecResult{}, nil
			}
			return appagentrun.ExecResult{ExitCode: 1}, nil
		}
		cloned[cmd.Args[len(cmd.Args)-1]] = true
		return appagentrun.ExecResult{}, nil
	}
	for _, repo := range []string{"acme/api", "other/api"} {
		res, err := f.call("clone_repository", `{"repository":"`+repo+`"}`)
		if err != nil || res.IsError || res.Summary != repo+" を clone した" || !strings.Contains(res.Content, "/workspace/"+repo) {
			t.Fatalf("%s: res = %+v, err = %v", repo, res, err)
		}
	}
	if !cloned["/workspace/acme/api"] || !cloned["/workspace/other/api"] {
		t.Errorf("cloned = %v", cloned)
	}
}

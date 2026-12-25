package appagentrun_test

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// gitWorld は作業場所と GitHub が共有する git のオブジェクト(blob・tree・commit)。tree の SHA は中身から決まるので、
// GitHub で作り直したツリーが作業場所のツリーと同じ中身なら同じ SHA になる。
type gitWorld struct {
	blobs   map[string][]byte
	trees   map[string]map[string]gitFile
	commits map[string]gitCommit
	seq     int
}

type gitFile struct{ mode, blob string }

type gitCommit struct {
	tree    string
	parents []string
	author  string // "Name <email> 1700000000 +0900"
	message string
}

func newGitWorld() *gitWorld {
	return &gitWorld{blobs: map[string][]byte{}, trees: map[string]map[string]gitFile{}, commits: map[string]gitCommit{}}
}

func gitBlobSHA(content []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

func (w *gitWorld) blob(content string) string {
	sha := gitBlobSHA([]byte(content))
	w.blobs[sha] = []byte(content)
	return sha
}

func (w *gitWorld) tree(files map[string]gitFile) string {
	h := sha1.New()
	for _, p := range slices.Sorted(maps.Keys(files)) {
		_, _ = fmt.Fprintf(h, "%s %s %s\n", files[p].mode, files[p].blob, p)
	}
	sha := hex.EncodeToString(h.Sum(nil))
	w.trees[sha] = maps.Clone(files)
	return sha
}

func (w *gitWorld) newSHA(prefix string) string {
	w.seq++
	s := sha1.Sum([]byte(fmt.Sprintf("%s-%d", prefix, w.seq)))
	return hex.EncodeToString(s[:])
}

// commit は親 parents[0] のツリーに edits(nil は消す)を重ねたコミットを作業場所に作る。
func (w *gitWorld) commit(parents []string, edits map[string]*gitFile, message string) string {
	files := map[string]gitFile{}
	if len(parents) > 0 {
		files = maps.Clone(w.trees[w.commits[parents[0]].tree])
	}
	for p, f := range edits {
		if f == nil {
			delete(files, p)
		} else {
			files[p] = *f
		}
	}
	sha := w.newSHA("sandbox")
	w.commits[sha] = gitCommit{tree: w.tree(files), parents: parents, author: "Agent Bot <bot@example.invalid> 1700000000 +0900", message: message}
	return sha
}

func (w *gitWorld) file(content string) *gitFile {
	return &gitFile{mode: "100644", blob: w.blob(content)}
}

// ancestors は sha とその祖先の集合。
func (w *gitWorld) ancestors(sha string) map[string]bool {
	seen := map[string]bool{}
	stack := []string{sha}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[s] {
			continue
		}
		seen[s] = true
		stack = append(stack, w.commits[s].parents...)
	}
	return seen
}

// gitSandbox は git のコマンドを gitWorld で答える作業場所。
type gitSandbox struct {
	appagentrun.Sandbox
	world    *gitWorld
	gh       *pushGitHub
	head     string
	tracking map[string]string
	cmds     []appagentrun.ExecCommand
	fetches  []appagentrun.FetchCommand
	// mirror は取得用のコンテナの写しのブランチ(取得したときの GitHub のブランチ)。
	mirror  map[string]github.BranchInfo
	ensured []string
	// uncloned は acme/api をまだ clone していないこと(git clone で false になる)。
	uncloned bool
	// override は先に見るコマンドの答え(ok が false なら普通に答える)。
	override func(args []string) (appagentrun.ExecResult, bool)
}

func (s *gitSandbox) Ensure(_ context.Context, _ agentrun.ID, image string) error {
	s.ensured = append(s.ensured, image)
	return nil
}

func (s *gitSandbox) Fetch(_ context.Context, _ agentrun.ID, cmd appagentrun.FetchCommand) (appagentrun.ExecResult, error) {
	s.fetches = append(s.fetches, cmd)
	if n := len(cmd.Args); n < 2 || !slices.Equal(cmd.Args[n-2:], []string{"/fetched/acme/api.git", "https://github.com/acme/api.git"}) {
		return appagentrun.ExecResult{ExitCode: 128, Stderr: []byte("fatal")}, nil
	}
	s.mirror = maps.Clone(s.gh.branches)
	return appagentrun.ExecResult{}, nil
}

func (s *gitSandbox) Exec(_ context.Context, _ agentrun.ID, cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
	s.cmds = append(s.cmds, cmd)
	a := cmd.Args
	if s.override != nil {
		if res, ok := s.override(a); ok {
			return res, nil
		}
	}
	ok := func(out string) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{Stdout: []byte(out)}, nil
	}
	fail := func(code int) (appagentrun.ExecResult, error) {
		return appagentrun.ExecResult{ExitCode: code, Stderr: []byte("fatal")}, nil
	}
	switch {
	case slices.Equal(a, []string{"test", "-d", "/workspace/acme/api/.git"}):
		if s.uncloned {
			return fail(1)
		}
		return ok("")
	case slices.Equal(a, cloneArgs("acme/api")):
		if s.mirror == nil {
			return fail(128)
		}
		s.uncloned = false
		return ok("")
	}
	if len(a) < 4 || a[0] != "git" || a[1] != "-C" || a[2] != "/workspace/acme/api" {
		return fail(128)
	}
	resolve := func(rev string) string {
		if rev == "HEAD" {
			return s.head
		}
		if sha, ok := s.tracking[rev]; ok {
			return sha
		}
		return rev
	}
	switch a[3] {
	case "rev-parse":
		if slices.Equal(a[4:], []string{"--verify", "HEAD^{tree}"}) {
			return ok(s.world.commits[s.head].tree + "\n")
		}
		if len(a) == 6 && a[4] == "--verify" && strings.HasSuffix(a[5], "^{commit}") {
			sha := resolve(strings.TrimSuffix(a[5], "^{commit}"))
			if _, found := s.world.commits[sha]; !found {
				return fail(128)
			}
			return ok(sha + "\n")
		}
	case "checkout":
		if len(a) == 7 && a[4] == "-B" {
			if _, found := s.world.commits[resolve(a[6])]; !found {
				return fail(128)
			}
			s.head = resolve(a[6])
			return ok("")
		}
	case "fetch":
		if len(a) == 8 && slices.Equal(a[4:7], []string{"--no-tags", "--", "/fetched/acme/api.git"}) {
			src, dst, _ := strings.Cut(strings.TrimPrefix(a[7], "+"), ":")
			b, found := s.mirror[strings.TrimPrefix(src, "refs/heads/")]
			if !found {
				return fail(128)
			}
			s.tracking[dst] = b.HeadSHA
			return ok("")
		}
	case "merge-base":
		if a[4] == "--is-ancestor" {
			if s.world.ancestors(resolve(a[6]))[resolve(a[5])] {
				return ok("")
			}
			return fail(1)
		}
		other := s.world.ancestors(resolve(a[5]))
		queue := []string{resolve(a[4])}
		for len(queue) > 0 {
			c := queue[0]
			queue = queue[1:]
			if other[c] {
				return ok(c + "\n")
			}
			queue = append(queue, s.world.commits[c].parents...)
		}
		return fail(1)
	case "rev-list":
		base, _, _ := strings.Cut(a[6], "..")
		exclude := s.world.ancestors(base)
		// 本物の git と同じく、マージの両側のコミットを並べる(親より後に)。
		var order []string
		seen := map[string]bool{}
		var visit func(c string)
		visit = func(c string) {
			if c == "" || exclude[c] || seen[c] {
				return
			}
			seen[c] = true
			for _, p := range s.world.commits[c].parents {
				visit(p)
			}
			order = append(order, c)
		}
		visit(s.head)
		var lines []string
		for _, c := range order {
			lines = append(lines, strings.Join(append([]string{c}, s.world.commits[c].parents...), " "))
		}
		if len(lines) == 0 {
			return ok("")
		}
		return ok(strings.Join(lines, "\n") + "\n")
	case "cat-file":
		switch a[4] {
		case "commit":
			c, found := s.world.commits[a[5]]
			if !found {
				return fail(128)
			}
			var b strings.Builder
			fmt.Fprintf(&b, "tree %s\n", c.tree)
			for _, p := range c.parents {
				fmt.Fprintf(&b, "parent %s\n", p)
			}
			fmt.Fprintf(&b, "author %s\ncommitter %s\n\n%s", c.author, c.author, c.message)
			return ok(b.String())
		case "-s":
			return ok(fmt.Sprintf("%d\n", len(s.world.blobs[a[5]])))
		case "blob":
			return ok(string(s.world.blobs[a[5]]))
		}
	case "diff-tree":
		from := s.world.trees[s.world.commits[a[7]].tree]
		to := s.world.trees[s.world.commits[a[8]].tree]
		var b strings.Builder
		zero := strings.Repeat("0", 40)
		for _, p := range slices.Sorted(maps.Keys(maps.Collect(func(yield func(string, bool) bool) {
			for k := range from {
				yield(k, true)
			}
			for k := range to {
				yield(k, true)
			}
		}))) {
			f, inFrom := from[p]
			g, inTo := to[p]
			switch {
			case !inFrom:
				fmt.Fprintf(&b, ":000000 %s %s %s A\x00%s\x00", g.mode, zero, g.blob, p)
			case !inTo:
				fmt.Fprintf(&b, ":%s 000000 %s %s D\x00%s\x00", f.mode, f.blob, zero, p)
			case f != g:
				fmt.Fprintf(&b, ":%s %s %s %s M\x00%s\x00", f.mode, g.mode, f.blob, g.blob, p)
			}
		}
		return ok(b.String())
	case "reset":
		if a[4] == "--soft" {
			s.head = resolve(a[5])
			return ok("")
		}
	}
	return fail(129)
}

// pushGitHub は push の道具が使う GitHub の API。コミットは gitWorld に足す。
type pushGitHub struct {
	appgithub.API
	world    *gitWorld
	repos    map[string]github.RepoInfo
	branches map[string]github.BranchInfo
	rules    map[string][]string // ブランチ名で引く ruleset の規則の type
	scopes   []github.TokenScope
	blobs    int
	created  []github.NewCommit
	refCalls []string
	ancestry int
	trees    int
	prs      []createdPR
	openPR   int // 0 でなければ、head のブランチに開いている PR の番号
	// treeOverride があれば CreateTree はその SHA を返す(作り直したツリーが合わない場合)。
	treeOverride string
	// heads は PullRequestHead が返す PR の head(番号で引く)。headReads は読んだ回数。
	heads     map[int]github.PullRequestHead
	headReads int
	// beforeUpdateRef があれば UpdateRef の初めに呼ぶ(確かめた後、ref を動かす直前に人が push した場合)。
	beforeUpdateRef func()
	// installations は Branch・OpenPullRequestForHead を呼んだインストールを呼んだ順に残す。
	installations []int64
}

func (g *pushGitHub) PullRequestHead(_ context.Context, _ int64, _ string, number int) (github.PullRequestHead, error) {
	g.headReads++
	h, ok := g.heads[number]
	if !ok {
		return github.PullRequestHead{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return h, nil
}

const writeToken = "ghs_WRITE_TOKEN_never_in_sandbox"

func (g *pushGitHub) APIForWorkspace(context.Context, workspace.ID) (appgithub.API, error) {
	return g, nil
}

func (g *pushGitHub) ReviewAppsForWorkspace(context.Context, workspace.ID) ([]github.ReviewApp, error) {
	return []github.ReviewApp{}, nil
}

func (g *pushGitHub) ReviewerForRepository(context.Context, workspace.ID, int64) (appgithub.API, int64, error) {
	return nil, 0, domain.ErrNotFound
}

func (g *pushGitHub) AppBots(context.Context, workspace.ID, int64) (int64, int64, error) {
	return 0, 0, domain.ErrNotFound
}

func (g *pushGitHub) ReviewerBot(context.Context, workspace.ID, int64) (int64, error) {
	return 0, nil
}

func (g *pushGitHub) Repo(_ context.Context, _ int64, fullName string) (github.RepoInfo, error) {
	info, ok := g.repos[fullName]
	if !ok {
		return github.RepoInfo{}, domain.ErrNotFound
	}
	return info, nil
}

func (g *pushGitHub) ScopedToken(_ context.Context, _ int64, scope github.TokenScope) (string, time.Time, error) {
	g.scopes = append(g.scopes, scope)
	if scope.Write {
		return writeToken, time.Now().Add(time.Hour), nil
	}
	return readToken, time.Now().Add(time.Hour), nil
}

func (g *pushGitHub) Branch(_ context.Context, installation int64, _, branch string) (github.BranchInfo, error) {
	g.installations = append(g.installations, installation)
	b, ok := g.branches[branch]
	if !ok {
		return github.BranchInfo{}, fmt.Errorf("%w: branch", domain.ErrNotFound)
	}
	return b, nil
}

func (g *pushGitHub) BranchRules(_ context.Context, _ int64, _, branch string) ([]string, error) {
	return g.rules[branch], nil
}

func (g *pushGitHub) CreateBlob(_ context.Context, _ int64, _ string, content []byte) (string, error) {
	g.blobs++
	sha := gitBlobSHA(content)
	g.world.blobs[sha] = content
	return sha, nil
}

func (g *pushGitHub) CreateTree(_ context.Context, _ int64, _, baseTree string, entries []github.TreeEntry) (string, error) {
	if len(entries) == 0 {
		return "", fmt.Errorf("%w: tree is empty", domain.ErrValidation)
	}
	base, ok := g.world.trees[baseTree]
	if !ok {
		return "", fmt.Errorf("%w: base tree", domain.ErrValidation)
	}
	files := maps.Clone(base)
	for _, e := range entries {
		if e.BlobSHA == "" {
			delete(files, e.Path)
			continue
		}
		if _, ok := g.world.blobs[e.BlobSHA]; !ok {
			return "", fmt.Errorf("%w: blob", domain.ErrValidation)
		}
		files[e.Path] = gitFile{mode: e.Mode, blob: e.BlobSHA}
	}
	g.trees++
	sha := g.world.tree(files)
	if g.treeOverride != "" {
		return g.treeOverride, nil
	}
	return sha, nil
}

func (g *pushGitHub) IsAncestor(_ context.Context, _ int64, _, ancestor, descendant string) (bool, error) {
	g.ancestry++
	if _, ok := g.world.commits[ancestor]; !ok {
		return false, fmt.Errorf("%w: commit", domain.ErrNotFound)
	}
	return g.world.ancestors(descendant)[ancestor], nil
}

func (g *pushGitHub) CommitTree(_ context.Context, _ int64, _, sha string) (string, error) {
	c, ok := g.world.commits[sha]
	if !ok {
		return "", domain.ErrNotFound
	}
	return c.tree, nil
}

func (g *pushGitHub) CreateCommit(_ context.Context, _ int64, _ string, nc github.NewCommit) (string, error) {
	for _, p := range nc.Parents {
		if _, ok := g.world.commits[p]; !ok {
			return "", fmt.Errorf("%w: parent", domain.ErrValidation)
		}
	}
	g.created = append(g.created, nc)
	sha := g.world.newSHA("github")
	g.world.commits[sha] = gitCommit{tree: nc.TreeSHA, parents: nc.Parents, message: nc.Message}
	return sha, nil
}

func (g *pushGitHub) CreateRef(_ context.Context, _ int64, _, branch, sha string) error {
	g.refCalls = append(g.refCalls, "create "+branch)
	if _, ok := g.branches[branch]; ok {
		return fmt.Errorf("%w: reference already exists", domain.ErrValidation)
	}
	g.branches[branch] = github.BranchInfo{Name: branch, HeadSHA: sha}
	return nil
}

func (g *pushGitHub) UpdateRef(_ context.Context, _ int64, _, branch, sha string) error {
	if g.beforeUpdateRef != nil {
		g.beforeUpdateRef()
	}
	g.refCalls = append(g.refCalls, "update "+branch)
	b := g.branches[branch]
	if !g.world.ancestors(sha)[b.HeadSHA] {
		return fmt.Errorf("update ref: %w: not a fast forward", domain.ErrConflict)
	}
	b.HeadSHA = sha
	g.branches[branch] = b
	return nil
}

// pushRuns は push の道具が使う run の Repository。
type pushRuns struct {
	appagentrun.Repository
	run      agentrun.Run
	claimErr error
	claims   int
	branches []agentrun.Branch
	// prs は run が出した PR の記録。savePRErr があれば SavePullRequest はそれで失敗する。
	prs       []appagentrun.AgentPullRequest
	savePRErr error
}

// SavePullRequest は本物と同じく、同じリポジトリ・番号の記録があれば何もしない。
func (f *pushRuns) SavePullRequest(_ context.Context, run agentrun.Run, repo int64, fullName string, number int) error {
	if f.savePRErr != nil {
		return f.savePRErr
	}
	if !slices.ContainsFunc(f.prs, func(p appagentrun.AgentPullRequest) bool { return p.RepositoryID == repo && p.Number == number }) {
		f.prs = append(f.prs, appagentrun.AgentPullRequest{RunID: run.ID, AgentID: run.AgentID, RepositoryID: repo, FullName: fullName, Number: number})
	}
	return nil
}

func (f *pushRuns) FindForUpdate(context.Context, agentrun.ID) (agentrun.Run, error) {
	return f.run, nil
}

// Save は run を上書きする(push の道具は最後の CI 待ちの結果を消すのに保存する)。
func (f *pushRuns) Save(_ context.Context, r agentrun.Run) error {
	f.run = r
	return nil
}

func (f *pushRuns) ClaimPush(_ context.Context, taskID task.ID, id agentrun.ID) error {
	if taskID != f.run.TaskID || id != f.run.ID {
		return errors.New("claim for another run")
	}
	f.claims++
	return f.claimErr
}

func (f *pushRuns) Find(context.Context, agentrun.ID) (agentrun.Run, error) { return f.run, nil }

func (f *pushRuns) Branches(context.Context, agentrun.ID) ([]agentrun.Branch, error) {
	return slices.Clone(f.branches), nil
}

func (f *pushRuns) SaveBranch(_ context.Context, b agentrun.Branch) error {
	f.branches = slices.DeleteFunc(f.branches, func(x agentrun.Branch) bool { return x.RepositoryID == b.RepositoryID })
	f.branches = append(f.branches, b)
	return nil
}

type pushTasks struct {
	appagentrun.TaskActions
	view apptask.TaskView
	err  error
}

func (f pushTasks) ReadAsAgent(context.Context, agentrun.Run, task.ID) (apptask.TaskView, []task.Task, error) {
	return f.view, nil, f.err
}

// pushKeys はワークスペースにあるタスクのキー(GitHub の取り込みが PR を紐づけるもの)。
type pushKeys map[string]task.ID

func (f pushKeys) FindForPullRequest(_ context.Context, _ workspace.ID, key task.Key) (appgithub.LinkedTask, bool, error) {
	id, ok := f[key.String()]
	return appgithub.LinkedTask{Task: id}, ok, nil
}

// pushFixture は push の道具のテストの世界。インストール 42 の acme/api(既定のブランチ main)を登録し、run は
// インストール 42 に決まっている。main の先頭は base、作業場所の HEAD も base。
type pushFixture struct {
	run      agentrun.Run
	world    *gitWorld
	sandbox  *gitSandbox
	github   *pushGitHub
	runs     *pushRuns
	prs      *prReader
	resolver *prResolver
	deps     appagentrun.ToolsDeps
	tools    *appagentrun.Tools
	base     string
	// allowWrites は mustFail で blob・tree を作ってから断るのを許す(ツリーの照合で断る場合)。
	allowWrites bool
}

const pushBranchName = "mdpj-20-login-screen-rewrite"

func newPushFixture(t *testing.T) *pushFixture {
	t.Helper()
	return newPushFixtureTitled(t, "Login screen rewrite")
}

// newPushFixtureTitled は run のタスクのタイトルを title にした newPushFixture。
func newPushFixtureTitled(t *testing.T, taskTitle string) *pushFixture {
	t.Helper()
	w := newGitWorld()
	base := w.commit(nil, map[string]*gitFile{"README.md": w.file("hello\n")}, "init\n")
	key, err := task.ParseKey("MDPJ-20")
	if err != nil {
		t.Fatal(err)
	}
	title, err := task.NewTitle(taskTitle)
	if err != nil {
		t.Fatal(err)
	}
	run := agentrun.Run{
		ID: agentrun.NewID(), WorkspaceID: workspace.ID(uuid.New()), ProjectID: project.NewID(), TaskID: task.NewID(),
		InstallationID: 42,
	}
	gh := &pushGitHub{
		world:    w,
		repos:    map[string]github.RepoInfo{"acme/api": {ID: 101, FullName: "acme/api", DefaultBranch: "main"}, "acme/other": {ID: 103, FullName: "acme/other", DefaultBranch: "main"}},
		branches: map[string]github.BranchInfo{"main": {Name: "main", HeadSHA: base, Classic: true}},
	}
	sb := &gitSandbox{world: w, gh: gh, head: base, tracking: map[string]string{}}
	runs := &pushRuns{run: run}
	repos := fakeWorkRepos{
		{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42},
		{GitHubRepositoryID: 103, FullName: "acme/other", InstallationID: 77},
	}
	prs := &prReader{views: []appgithub.PullRequestView{}}
	resolver := &prResolver{}
	deps := appagentrun.ToolsDeps{
		Tasks:   pushTasks{view: apptask.TaskView{Task: task.Task{ID: run.TaskID, Title: title}, Key: key}},
		Sandbox: sb, GitHub: gh, WorkRepos: repos, Runs: runs, DefaultImage: defaultImage, Tx: directTx{},
		TaskKeys:     pushKeys{"MDPJ-20": run.TaskID, "MDPJ-21": task.NewID(), "TM-3": task.NewID()},
		PullRequests: prs, Repos: resolver,
	}
	return &pushFixture{
		run: run, world: w, sandbox: sb, github: gh, runs: runs, prs: prs, resolver: resolver, deps: deps,
		tools: appagentrun.NewTools(deps), base: base,
	}
}

// unregisterAPI は acme/api をプロジェクトの登録から外し、ワークスペースの App のインストール 42 から引けるようにする
// (紐づいた PR があれば道具で扱える)。
func (f *pushFixture) unregisterAPI() {
	f.deps.WorkRepos = fakeWorkRepos{{GitHubRepositoryID: 103, FullName: "acme/other", InstallationID: 77}}
	f.resolver.choices = []appgithub.RepositoryChoice{{ID: 101, FullName: "acme/api", InstallationID: 42}}
	f.tools = appagentrun.NewTools(f.deps)
}

// hideAPI は unregisterAPI のうえで、acme/api を依頼者の見られないプロジェクトにだけ登録があるものにする(紐づけだけでは
// 使えない)。返す値で、誰のために確かめたかを読める。
func (f *pushFixture) hideAPI() *hiddenRepos {
	f.unregisterAPI()
	hidden := &hiddenRepos{fakeWorkRepos: f.deps.WorkRepos.(fakeWorkRepos), hidden: []int64{101}}
	f.deps.WorkRepos = hidden
	f.tools = appagentrun.NewTools(f.deps)
	return hidden
}

func (f *pushFixture) push() (agentrun.ToolResult, error) {
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_p", Name: "push_branch", Input: json.RawMessage(`{"repository":"acme/api"}`)})
}

// work は作業場所の HEAD に edits のコミットを足す。
func (f *pushFixture) work(edits map[string]*gitFile, message string) string {
	f.sandbox.head = f.world.commit([]string{f.sandbox.head}, edits, message)
	return f.sandbox.head
}

// mustPush は push が成功することを確かめる。
func (f *pushFixture) mustPush(t *testing.T) agentrun.ToolResult {
	t.Helper()
	res, err := f.push()
	if err != nil || res.IsError {
		t.Fatalf("push: res = %+v, err = %v", res, err)
	}
	return res
}

// mustFail は push が is_error になり(Executor が is_error にするドメインエラーを含む)、ref を動かさないことを確かめ、
// モデルに返る文を返す。
func (f *pushFixture) mustFail(t *testing.T) string {
	t.Helper()
	blobs, trees, created, refs := f.github.blobs, f.github.trees, len(f.github.created), len(f.github.refCalls)
	defer func() {
		if len(f.github.created) != created || len(f.github.refCalls) != refs {
			t.Errorf("断ったのにコミットを作るか ref を動かした: created = %+v, refCalls = %v", f.github.created[created:], f.github.refCalls[refs:])
		}
		if !f.allowWrites && (f.github.blobs != blobs || f.github.trees != trees) {
			t.Errorf("断ったのに blob(%d)か tree(%d)を作った", f.github.blobs-blobs, f.github.trees-trees)
		}
	}()
	res, err := f.push()
	if err != nil {
		if !errors.Is(err, domain.ErrValidation) && !errors.Is(err, domain.ErrConflict) && !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want is_error", err)
		}
		return err.Error()
	}
	if !res.IsError {
		t.Fatalf("res = %+v, want is_error", res)
	}
	return res.Content
}

func TestPush_NewBranchRecreatesCommits(t *testing.T) {
	f := newPushFixture(t)
	c1 := f.work(map[string]*gitFile{"a.go": f.world.file("package a\n"), "run.sh": {mode: "100755", blob: f.world.blob("#!/bin/sh\n")}}, "a を足す\n\n本文\n")
	c2 := f.work(map[string]*gitFile{"README.md": nil, "link": {mode: "120000", blob: f.world.blob("a.go")}}, "README を消す\n")
	res := f.mustPush(t)

	b, ok := f.github.branches[pushBranchName]
	if !ok {
		t.Fatalf("branches = %v", f.github.branches)
	}
	if f.world.commits[b.HeadSHA].tree != f.world.commits[c2].tree {
		t.Error("GitHub の先頭のツリーが作業場所と違う")
	}
	if len(f.github.created) != 2 || f.github.created[0].Parents[0] != f.base || f.github.created[1].Message != "README を消す\n" {
		t.Errorf("created = %+v", f.github.created)
	}
	first := f.github.created[0]
	if first.Message != "a を足す\n\n本文\n" {
		t.Errorf("first = %+v", first)
	}
	if !slices.Equal(f.github.refCalls, []string{"create " + pushBranchName}) {
		t.Errorf("refCalls = %v", f.github.refCalls)
	}
	if f.sandbox.head != b.HeadSHA || f.sandbox.head == c2 || c1 == "" {
		t.Errorf("作業場所の HEAD を GitHub の先頭に合わせていない: %s", f.sandbox.head)
	}
	if want := []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: pushBranchName, ExpectedHead: b.HeadSHA, PushedByRun: true}}; !slices.Equal(f.runs.branches, want) {
		t.Errorf("branches = %+v", f.runs.branches)
	}
	if res.Summary != "acme/api の "+pushBranchName+" に 2 個のコミットを push した" {
		t.Errorf("summary = %q", res.Summary)
	}
	if !strings.Contains(res.Content, "SHA") {
		t.Errorf("content にコミットの SHA が変わることが書かれていない: %s", res.Content)
	}
	if f.runs.claims != 1 {
		t.Errorf("claims = %d", f.runs.claims)
	}
}

func TestPush_RejectsUnregisteredRepository(t *testing.T) {
	f := newPushFixture(t)
	f.github.repos["acme/secret"] = github.RepoInfo{ID: 999, FullName: "acme/secret", DefaultBranch: "main"}
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "x\n")
	res, err := f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "t", Name: "push_branch", Input: json.RawMessage(`{"repository":"acme/secret"}`)})
	if !failsAsTool(res, err) {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if f.runs.claims != 0 || len(f.sandbox.cmds) != 0 || len(f.github.created) != 0 {
		t.Error("登録されていないリポジトリで push を進めた")
	}
}

func TestPush_RejectsOtherInstallationRepository(t *testing.T) {
	f := newPushFixture(t)
	res, err := f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "t", Name: "push_branch", Input: json.RawMessage(`{"repository":"acme/other"}`)})
	if !failsAsTool(res, err) {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if f.runs.claims != 0 || len(f.sandbox.cmds) != 0 {
		t.Error("別のインストールのリポジトリで push を進めた")
	}
}

func TestPush_RequiresClone(t *testing.T) {
	f := newPushFixture(t)
	f.runs.run.InstallationID = 0
	if msg := f.mustFail(t); !strings.Contains(msg, "clone_repository") {
		t.Errorf("msg = %s", msg)
	}
	if f.runs.claims != 0 {
		t.Error("clone の前に権利を取った")
	}
}

func TestPush_OtherRunHoldsClaim(t *testing.T) {
	f := newPushFixture(t)
	f.runs.claimErr = fmt.Errorf("%w: push claim", domain.ErrConflict)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "x\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "別の run がこのタスクで作業中です") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.sandbox.cmds) != 0 || len(f.github.created) != 0 || len(f.runs.branches) != 0 {
		t.Error("権利を取れないのに push を進めた")
	}
}

func TestPush_TreeMismatchLeavesRefUntouched(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "x\n")
	f.github.treeOverride = strings.Repeat("e", 40)
	f.allowWrites = true
	if msg := f.mustFail(t); !strings.Contains(msg, "ツリーが作業場所のツリーと合いません") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.github.created) != 0 {
		t.Errorf("ツリーが合わないのにコミットを作った: %+v", f.github.created)
	}
	if _, ok := f.github.branches[pushBranchName]; ok {
		t.Error("ブランチを作った")
	}
}

func TestPush_NewBranchBaseIsMergeBase(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "x\n")
	// main が先に進んでいても rebase を求めず、分かれた点から作る。
	main2 := f.world.commit([]string{f.base}, map[string]*gitFile{"other.txt": f.world.file("o")}, "main\n")
	f.github.branches["main"] = github.BranchInfo{Name: "main", HeadSHA: main2, Classic: true}
	f.mustPush(t)
	if len(f.github.created) != 1 || !slices.Equal(f.github.created[0].Parents, []string{f.base}) {
		t.Errorf("created = %+v", f.github.created)
	}
	if f.github.ancestry != 1 {
		t.Errorf("base が既定のブランチの上にあるかを GitHub で確かめていない(%d 回)", f.github.ancestry)
	}
}

func TestPush_RejectsNewBranchBaseOffDefaultBranch(t *testing.T) {
	for name, base := range map[string]func(f *pushFixture) string{
		// 別のブランチの、workflows を変えたコミット(GitHub にある)。
		"other branch": func(f *pushFixture) string {
			evil := f.world.commit([]string{f.base}, map[string]*gitFile{".github/workflows/ci.yml": f.world.file("on: push")}, "evil\n")
			f.github.branches["evil"] = github.BranchInfo{Name: "evil", HeadSHA: evil}
			return evil
		},
		// GitHub に無いコミット。
		"unknown": func(*pushFixture) string { return strings.Repeat("d", 40) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newPushFixture(t)
			lie := base(f)
			parent := lie
			if _, ok := f.world.commits[lie]; !ok {
				parent = f.base
			}
			f.sandbox.head = f.world.commit([]string{parent}, map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
			// 作業場所の git が分かれた点を偽る。
			f.sandbox.override = func(args []string) (appagentrun.ExecResult, bool) {
				if len(args) > 4 && args[3] == "merge-base" && args[4] == "HEAD" {
					return appagentrun.ExecResult{Stdout: []byte(lie + "\n")}, true
				}
				return appagentrun.ExecResult{}, false
			}
			want := map[string]string{"other branch": "から分かれていません", "unknown": "GitHub にありません"}[name]
			if msg := f.mustFail(t); !strings.Contains(msg, want) {
				t.Errorf("msg = %s, want %q", msg, want)
			}
			if f.github.blobs != 0 || len(f.github.created) != 0 {
				t.Errorf("blobs = %d, created = %+v", f.github.blobs, f.github.created)
			}
		})
	}
}

func TestPush_SavedBranchWithoutRefIsCreated(t *testing.T) {
	f := newPushFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: "mdpj-20-saved"}}
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "x\n")
	f.mustPush(t)
	if !slices.Equal(f.github.refCalls, []string{"create mdpj-20-saved"}) {
		t.Errorf("refCalls = %v", f.github.refCalls)
	}
}

func TestPush_RejectsDefaultBranch(t *testing.T) {
	f := newPushFixture(t)
	f.github.branches["main"] = github.BranchInfo{Name: "main", HeadSHA: f.base}
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: "main"}}
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "x\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "既定のブランチ") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.github.created) != 0 {
		t.Error("コミットを作った")
	}
}

func TestPush_RejectsProtectedBranch(t *testing.T) {
	f := newPushFixture(t)
	f.github.branches["release"] = github.BranchInfo{Name: "release", HeadSHA: f.base, Classic: true}
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: "release"}}
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "x\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "保護されたブランチ") {
		t.Errorf("msg = %s", msg)
	}
}

// 全ブランチに付く署名必須の ruleset だけなら、GitHub は protected: true を返しても push できる。
func TestPush_ExistingBranchWithSignatureRuleOnly(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: f.github.branches[pushBranchName].HeadSHA, Protected: true}
	f.github.rules = map[string][]string{pushBranchName: {"required_signatures"}}
	f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	f.mustPush(t)
	if !slices.Equal(f.github.refCalls, []string{"create " + pushBranchName, "update " + pushBranchName}) {
		t.Errorf("refCalls = %v", f.github.refCalls)
	}
}

func TestPush_RefusesBranchRequiringPullRequest(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	f.github.rules = map[string][]string{pushBranchName: {"required_signatures", "pull_request"}}
	f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "保護されたブランチ") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RefusesClassicProtection(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: f.github.branches[pushBranchName].HeadSHA, Protected: true, Classic: true}
	f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "保護されたブランチ") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RejectsWorkflowChange(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "ok\n")
	f.work(map[string]*gitFile{".github/workflows/ci.yml": f.world.file("on: push")}, "ci\n")
	// mustFail は、1 つ目のコミットの blob・tree・コミットも作らないことを確かめる(全部を確かめてから書く)。
	if msg := f.mustFail(t); !strings.Contains(msg, ".github/workflows/ を変えるコミットは push できません") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RejectsWorkflowDeletion(t *testing.T) {
	f := newPushFixture(t)
	f.base = f.world.commit([]string{f.base}, map[string]*gitFile{".github/workflows/ci.yml": f.world.file("on: push")}, "ci\n")
	f.github.branches["main"] = github.BranchInfo{Name: "main", HeadSHA: f.base, Classic: true}
	f.sandbox.head = f.base
	f.work(map[string]*gitFile{".github/workflows/ci.yml": nil}, "rm ci\n")
	if msg := f.mustFail(t); !strings.Contains(msg, ".github/workflows/") {
		t.Errorf("msg = %s", msg)
	}
}

// AI エージェント向けの指示ファイル(どの階層の CLAUDE.md・AGENTS.md、.claude・.agents の下)を変えるコミットは push しない。
func TestPush_RejectsAgentInstructionFiles(t *testing.T) {
	for _, path := range []string{"CLAUDE.md", "web/AGENTS.md", ".claude/settings.json", ".agents/skills/x/SKILL.md"} {
		f := newPushFixture(t)
		f.work(map[string]*gitFile{path: f.world.file("x")}, "edit\n")
		if msg := f.mustFail(t); !strings.Contains(msg, "AI エージェント向けの指示ファイル") {
			t.Errorf("%s: msg = %s", path, msg)
		}
	}
}

// タイトルにほかのタスクのキーの形(MDPJ 21)を含んでも、ブランチ名にそのキーを作らない(キーだけの名前にする)。
func TestPush_BranchNameDropsTitleWithOtherKey(t *testing.T) {
	f := newPushFixtureTitled(t, "MDPJ 21 bug")
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	if !slices.Equal(f.github.refCalls, []string{"create mdpj-20"}) || f.runs.branches[0].Name != "mdpj-20" {
		t.Errorf("refCalls = %v, branches = %+v", f.github.refCalls, f.runs.branches)
	}
}

// 作業場所の rev-list が途中に空白だけの行を返しても、agent は落ちずに断る。
func TestPush_RejectsMalformedRevList(t *testing.T) {
	f := newPushFixture(t)
	c1 := f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	c2 := f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	f.sandbox.override = func(args []string) (appagentrun.ExecResult, bool) {
		if slices.Contains(args, "rev-list") {
			return appagentrun.ExecResult{Stdout: []byte(c1 + " " + f.base + "\n \n" + c2 + " " + c1 + "\n")}, true
		}
		return appagentrun.ExecResult{}, false
	}
	if msg := f.mustFail(t); !strings.Contains(msg, "rev-list") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RejectsSubmodule(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"vendor/lib": {mode: "160000", blob: strings.Repeat("a", 40)}}, "sub\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "サブモジュール") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RejectsMergeCommit(t *testing.T) {
	f := newPushFixture(t)
	c1 := f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	side := f.world.commit([]string{f.base}, map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	f.sandbox.head = f.world.commit([]string{c1, side}, map[string]*gitFile{"b.go": f.world.file("y")}, "merge\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "マージ") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RejectsTooManyCommits(t *testing.T) {
	f := newPushFixture(t)
	for i := range 100 {
		f.work(map[string]*gitFile{"a.go": f.world.file(fmt.Sprint(i))}, "c\n")
	}
	f.mustPush(t)
	for i := range 101 {
		f.work(map[string]*gitFile{"b.go": f.world.file(fmt.Sprint(i))}, "c\n")
	}
	if msg := f.mustFail(t); !strings.Contains(msg, "1 回の push は 100 コミットまでです。まとめてください") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_NoCommitsIsError(t *testing.T) {
	f := newPushFixture(t)
	if msg := f.mustFail(t); !strings.Contains(msg, "push するコミットがありません") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RejectsOversizedBlob(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"big.bin": f.world.file(strings.Repeat("x", 1<<20+1))}, "big\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "big.bin") {
		t.Errorf("msg = %s", msg)
	}
	if f.github.blobs != 0 {
		t.Error("大きすぎる blob を送った")
	}
}

func TestPush_RejectsTruncatedBlob(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.bin": f.world.file("\x00\x01binary\xff")}, "bin\n")
	f.sandbox.override = func(args []string) (appagentrun.ExecResult, bool) {
		if len(args) > 4 && args[3] == "cat-file" && args[4] == "blob" {
			return appagentrun.ExecResult{Stdout: []byte("\x00\x01bin")}, true
		}
		return appagentrun.ExecResult{}, false
	}
	if msg := f.mustFail(t); !strings.Contains(msg, "全部は読めません") {
		t.Errorf("msg = %s", msg)
	}
	if f.github.blobs != 0 {
		t.Error("切れた blob を送った")
	}
}

func TestPush_SecondPushReusesBranch(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	first := f.github.branches[pushBranchName].HeadSHA
	f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	res := f.mustPush(t)
	if !slices.Equal(f.github.refCalls, []string{"create " + pushBranchName, "update " + pushBranchName}) {
		t.Errorf("refCalls = %v", f.github.refCalls)
	}
	if len(f.github.created) != 2 || !slices.Equal(f.github.created[1].Parents, []string{first}) {
		t.Errorf("created = %+v", f.github.created)
	}
	if len(f.runs.branches) != 1 || res.Summary != "acme/api の "+pushBranchName+" に 1 個のコミットを push した" {
		t.Errorf("branches = %+v, summary = %q", f.runs.branches, res.Summary)
	}
}

func TestPush_NotFastForwardIsError(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	// 誰かがリモートのブランチを進めた。作業場所はそれを取り込まずにコミットを足す。
	head := f.github.branches[pushBranchName]
	other := f.world.commit([]string{head.HeadSHA}, map[string]*gitFile{"c.go": f.world.file("z")}, "other\n")
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: other}
	f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	if msg := f.mustFail(t); !strings.Contains(msg, "git rebase refs/remotes/origin/"+pushBranchName) {
		t.Errorf("msg = %s", msg)
	}
}

func TestPush_RefUpdateConflictIsError(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	// コミットを作っている間にリモートが進んだ(UpdateRef が早送りでない)。
	head := f.github.branches[pushBranchName].HeadSHA
	f.sandbox.override = func(args []string) (appagentrun.ExecResult, bool) {
		if len(args) > 3 && args[3] == "diff-tree" {
			moved := f.world.commit([]string{head}, map[string]*gitFile{"c.go": f.world.file("z")}, "other\n")
			f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: moved}
			f.sandbox.override = nil
		}
		return appagentrun.ExecResult{}, false
	}
	res, err := f.push()
	if err != nil || !res.IsError || !strings.Contains(res.Content, "リモートのブランチが先に進んでいます") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestPush_NewBranchGetsSuffixWhenTaken(t *testing.T) {
	f := newPushFixture(t)
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: f.base}
	f.github.branches[pushBranchName+"-v2"] = github.BranchInfo{Name: pushBranchName + "-v2", HeadSHA: f.base}
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	if want := pushBranchName + "-v3"; !slices.Equal(f.github.refCalls, []string{"create " + want}) || f.runs.branches[0].Name != want {
		t.Errorf("refCalls = %v, branches = %+v", f.github.refCalls, f.runs.branches)
	}
}

func TestPush_RerunAfterCrashIsNoop(t *testing.T) {
	f := newPushFixture(t)
	local := f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	// ref を動かした後、作業場所を合わせる前に落ちた: 作業場所の HEAD はまだ自分のコミット(SHA は GitHub と違う)。
	f.sandbox.head = local
	created, refs := len(f.github.created), len(f.github.refCalls)
	res := f.mustPush(t)
	if !strings.Contains(res.Content, "push 済み") {
		t.Errorf("content = %s", res.Content)
	}
	if len(f.github.created) != created || len(f.github.refCalls) != refs || f.github.blobs != 1 {
		t.Error("push 済みなのにまた作った")
	}
	if f.sandbox.head != f.github.branches[pushBranchName].HeadSHA {
		t.Error("作業場所を GitHub の先頭に合わせていない")
	}
}

// push してブランチの先頭を動かすと、run の最後の CI 待ちの結果を消す(push の前のコミットの結果になる)。先頭を動かさない
// 呼び直し(push 済み)では消さない。
func TestPush_ClearsLastCI(t *testing.T) {
	f := newPushFixture(t)
	local := f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.runs.run.LastCI = agentrun.CIPassed
	f.mustPush(t)
	if f.runs.run.LastCI != "" {
		t.Errorf("LastCI after push = %q, want empty", f.runs.run.LastCI)
	}
	f.runs.run.LastCI = agentrun.CIPassed
	f.sandbox.head = local
	if res := f.mustPush(t); !strings.Contains(res.Content, "push 済み") {
		t.Fatalf("content = %s", res.Content)
	}
	if !f.runs.run.LastCI.IsPassed() {
		t.Errorf("LastCI after a no-op push = %q, want passed", f.runs.run.LastCI)
	}
}

// ref を動かした後、記録を残す前に落ちて呼び直したら、push 済みとして返し、GitHub の先頭を push した先頭として記録する
// (最初の push は記録の先頭が無く、2 回目からは記録の先頭から先へ進んでいる)。
func TestPush_RerunAfterCrashRecordsHead(t *testing.T) {
	for name, second := range map[string]bool{"最初の push": false, "2 回目の push": true} {
		t.Run(name, func(t *testing.T) {
			f := newPushFixture(t)
			if second {
				f.work(map[string]*gitFile{"a.go": f.world.file("a\n")}, "a\n")
				f.mustPush(t)
			}
			before := slices.Clone(f.runs.branches)
			local := f.work(map[string]*gitFile{"b.go": f.world.file("b\n")}, "b\n")
			f.mustPush(t)
			head := f.github.branches[pushBranchName].HeadSHA
			f.runs.branches = before
			if !second {
				f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: pushBranchName}}
			}
			f.sandbox.head = local

			res := f.mustPush(t)

			if !strings.Contains(res.Content, "push 済み") {
				t.Errorf("content = %s", res.Content)
			}
			if b := f.runs.branches[0]; b.ExpectedHead != head || b.PullRequest != 0 {
				t.Errorf("branch = %+v, want ExpectedHead %s", b, head)
			}
		})
	}
}

// 前回の push の後に人がブランチを古いコミットに戻していたら(push a・push b の後に a へ戻した)、作業場所に残った b を
// push し直さずに断る(作業場所の HEAD は戻した先頭から続くので、確かめないと b も c も早送りで入ってしまう)。ref と記録は
// 動かさず、ずれた回数も数えない。
func TestPush_OwnBranchResetIsRefused(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("a\n")}, "a\n")
	f.mustPush(t)
	a := f.github.branches[pushBranchName].HeadSHA
	f.work(map[string]*gitFile{"b.go": f.world.file("b\n")}, "b\n")
	f.mustPush(t)
	b := f.github.branches[pushBranchName].HeadSHA
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: a}
	f.work(map[string]*gitFile{"c.go": f.world.file("c\n")}, "c\n")

	msg := f.mustFail(t)

	want := "ブランチ " + pushBranchName + " の先頭が、前回の push の後に戻されたか書き換えられたので push しません(人が落としたコミットを戻さないため)。" +
		"このブランチの PR があれば checkout_pull_request で取り直してから作業をやり直し、無ければそのことを最後の応答に書いて終えてください。"
	if !strings.Contains(msg, want) {
		t.Errorf("msg = %s\nwant  %s", msg, want)
	}
	if got := f.github.branches[pushBranchName].HeadSHA; got != a {
		t.Errorf("ref を動かした: %s", got)
	}
	if r := f.runs.branches[0]; r.ExpectedHead != b || r.HeadMoves != 0 || r.PullRequest != 0 {
		t.Errorf("branch = %+v, want ExpectedHead %s without moves", r, b)
	}
}

// 戻した先頭と作業場所のツリーが同じでも(作業場所も戻した)、push 済みとして記録の先頭を戻さない(作業場所の出力だけで
// 記録を戻すと、次の push で落とされたコミットを push し直せる)。
func TestPush_OwnBranchResetSameTreeIsRefused(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("a\n")}, "a\n")
	f.mustPush(t)
	a := f.github.branches[pushBranchName].HeadSHA
	f.work(map[string]*gitFile{"b.go": f.world.file("b\n")}, "b\n")
	f.mustPush(t)
	b := f.github.branches[pushBranchName].HeadSHA
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: a}
	f.sandbox.head = a

	if msg := f.mustFail(t); !strings.Contains(msg, "前回の push の後に戻されたか書き換えられた") {
		t.Errorf("msg = %s", msg)
	}
	if r := f.runs.branches[0]; r.ExpectedHead != b {
		t.Errorf("branch = %+v, want ExpectedHead %s", r, b)
	}
}

// 記録の先頭が GitHub に無い(書き換えで消えた)ときも、戻されたか書き換えられたものとして断る。
func TestPush_OwnBranchUnknownExpectedHeadIsRefused(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("a\n")}, "a\n")
	f.mustPush(t)
	f.runs.branches[0].ExpectedHead = strings.Repeat("e", 40)
	f.work(map[string]*gitFile{"b.go": f.world.file("b\n")}, "b\n")

	if msg := f.mustFail(t); !strings.Contains(msg, "前回の push の後に戻されたか書き換えられた") {
		t.Errorf("msg = %s", msg)
	}
}

// 前回の push の後に人が先へ進めた(記録の先頭から続く)だけなら、今までどおり rebase を求め、rebase した後の push は通って
// その先頭を記録する。
func TestPush_OwnBranchForwardMoveAsksForRebase(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("a\n")}, "a\n")
	f.mustPush(t)
	human := f.world.commit([]string{f.github.branches[pushBranchName].HeadSHA}, map[string]*gitFile{"h.go": f.world.file("h\n")}, "人が足した\n")
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: human}
	f.work(map[string]*gitFile{"b.go": f.world.file("b\n")}, "b\n")

	if msg := f.mustFail(t); !strings.Contains(msg, "git rebase refs/remotes/origin/"+pushBranchName) {
		t.Errorf("msg = %s", msg)
	}

	f.sandbox.head = human
	f.work(map[string]*gitFile{"b.go": f.world.file("b\n")}, "b\n")
	f.mustPush(t)

	head := f.github.branches[pushBranchName].HeadSHA
	if last := f.github.created[len(f.github.created)-1]; !slices.Equal(last.Parents, []string{human}) {
		t.Errorf("created = %+v, want on top of %s", last, human)
	}
	if r := f.runs.branches[0]; r.ExpectedHead != head || r.HeadMoves != 0 {
		t.Errorf("branch = %+v, want ExpectedHead %s", r, head)
	}
}

func TestPush_WriteTokenNeverSentToSandbox(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")
	f.mustPush(t)
	f.work(map[string]*gitFile{"b.go": f.world.file("y")}, "b\n")
	f.mustPush(t)
	for _, s := range f.github.scopes {
		if s.Write || !slices.Equal(s.RepositoryIDs, []int64{101}) {
			t.Errorf("scope = %+v", s)
		}
	}
	if len(f.github.scopes) == 0 {
		t.Error("読み取りのトークンで fetch していない")
	}
	for _, c := range f.sandbox.cmds {
		all := strings.Join(c.Args, " ") + string(c.Stdin)
		if strings.Contains(all, writeToken) || strings.Contains(all, readToken) {
			t.Errorf("トークンがエージェントのコンテナに渡った: %+v", c)
		}
		if slices.Contains(c.Args, "push") {
			t.Errorf("作業場所で git push した: %v", c.Args)
		}
	}
	for _, c := range f.sandbox.fetches {
		all := strings.Join(c.Args, " ")
		if strings.Contains(all, readToken) {
			t.Error("読み取りのトークンが Secrets の外にある")
		}
		for k, v := range c.Secrets {
			all += k + v
		}
		if strings.Contains(all, writeToken) {
			t.Error("書き込みのトークンが取得用のコンテナに渡った")
		}
	}
}

type createdPR struct{ head, base, title, body string }

func (g *pushGitHub) OpenPullRequestForHead(_ context.Context, installation int64, fullName, branch string) (int, string, error) {
	g.installations = append(g.installations, installation)
	if g.openPR == 0 {
		return 0, "", domain.ErrNotFound
	}
	return g.openPR, fmt.Sprintf("https://github.com/%s/pull/%d", fullName, g.openPR), nil
}

func (g *pushGitHub) CreatePullRequest(_ context.Context, _ int64, fullName, head, base, title, body string) (int, string, error) {
	g.prs = append(g.prs, createdPR{head, base, title, body})
	n := 100 + len(g.prs)
	return n, fmt.Sprintf("https://github.com/%s/pull/%d", fullName, n), nil
}

func (f *pushFixture) createPR(input string) (agentrun.ToolResult, error) {
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_pr", Name: "create_pull_request", Input: json.RawMessage(input)})
}

// pushed は run がブランチを push した状態にする(DB の記録と GitHub の ref)。
func (f *pushFixture) pushed() {
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: pushBranchName}}
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: f.base}
}

// ブランチ名を DB に記録しても、push が ref を作る前に失敗していれば GitHub にブランチは無い。PR を出さずに push を促す。
func TestCreatePR_RequiresBranchOnGitHub(t *testing.T) {
	f := newPushFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: pushBranchName}}

	res, err := f.createPR(`{"repository":"acme/api","title":"t","body":"b"}`)

	if !failsAsTool(res, err) || !strings.Contains(res.Content+fmt.Sprint(err), "先に push_branch で push してください") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.github.prs) != 0 {
		t.Error("ブランチが無いのに PR を作った")
	}
}

// エージェントが書いたタイトル・本文で、ワークスペースにあるほかのタスクのキーを閉じる形で書いていたら、PR を出さずに
// Refs で書くよう促す(マージでほかのタスクを動かさない)。参照の形や、タスクに当たらないキーの形の語(UTF-8 など)なら出す。
func TestCreatePR_RejectsClosingOtherTasks(t *testing.T) {
	for _, in := range []string{
		`{"repository":"acme/api","title":"ログイン画面","body":"Closes MDPJ-21"}`,
		`{"repository":"acme/api","title":"MDPJ-21 も直す","body":"b"}`,
		`{"repository":"acme/api","title":"t","body":"Closes MDPJ-20, Fixes TM-3"}`,
	} {
		f := newPushFixture(t)
		f.pushed()

		res, err := f.createPR(in)

		if !failsAsTool(res, err) || !strings.Contains(res.Content+fmt.Sprint(err), "Refs ") {
			t.Errorf("%s: res = %+v, err = %v, want is_error asking for Refs", in, res, err)
		}
		if len(f.github.prs) != 0 {
			t.Errorf("%s: ほかのタスクを閉じる PR を作った", in)
		}
	}

	for _, in := range []string{
		`{"repository":"acme/api","title":"t","body":"直した。\nRefs MDPJ-21"}`,
		`{"repository":"acme/api","title":"UTF-8 の扱いを直す","body":"SHA-256 と MDPJ-99 も見た"}`,
	} {
		f := newPushFixture(t)
		f.pushed()
		res, err := f.createPR(in)
		if err != nil || res.IsError || len(f.github.prs) != 1 {
			t.Errorf("%s: res = %+v, err = %v, prs = %+v, want a PR", in, res, err, f.github.prs)
		}
	}
}

// 直す前に記録したブランチの名前がほかのタスクのキーを含むなら、タイトルと本文が正しくても PR を出さない。
func TestCreatePR_RejectsBranchClosingOtherTasks(t *testing.T) {
	f := newPushFixture(t)
	const name = "mdpj-20-mdpj-21-bug"
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: name}}
	f.github.branches[name] = github.BranchInfo{Name: name, HeadSHA: f.base}

	res, err := f.createPR(`{"repository":"acme/api","title":"ログイン画面","body":"直した"}`)

	if !failsAsTool(res, err) || !strings.Contains(res.Content+fmt.Sprint(err), "MDPJ-21") {
		t.Errorf("res = %+v, err = %v, want is_error naming MDPJ-21", res, err)
	}
	if len(f.github.prs) != 0 {
		t.Errorf("ほかのタスクを閉じるブランチから PR を作った: %+v", f.github.prs)
	}
}

func TestCreatePR_RequiresPushedBranch(t *testing.T) {
	f := newPushFixture(t)
	res, err := f.createPR(`{"repository":"acme/api","title":"t","body":"b"}`)
	if !failsAsTool(res, err) || !strings.Contains(res.Content+fmt.Sprint(err), "push_branch") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.github.prs) != 0 {
		t.Error("push していないのに PR を作った")
	}
}

func TestCreatePR_ReturnsExistingOpenPR(t *testing.T) {
	f := newPushFixture(t)
	f.pushed()
	f.github.openPR = 7
	res, err := f.createPR(`{"repository":"acme/api","title":"t","body":"b"}`)
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if !strings.Contains(res.Content, "#7") || !strings.Contains(res.Content, "https://github.com/acme/api/pull/7") {
		t.Errorf("content = %q", res.Content)
	}
	if len(f.github.prs) != 0 {
		t.Error("開いている PR があるのに作った")
	}
}

// 出した PR を run の記録に残す(自動のレビューは、この記録にある PR だけを見る)。PR を作った後、記録の前に落ちても、再開で
// 「既に開いている」と分かった PR を記録する。先に出した run の記録があれば変えない。
func TestCreatePullRequest_RecordsNumber(t *testing.T) {
	const input = `{"repository":"acme/api","title":"t","body":"b"}`
	record := func(id agentrun.ID, n int) []appagentrun.AgentPullRequest {
		return []appagentrun.AgentPullRequest{{RunID: id, RepositoryID: 101, FullName: "acme/api", Number: n}}
	}
	f := newPushFixture(t)
	f.pushed()
	f.runs.savePRErr = errors.New("DB に繋がらない")
	if _, err := f.createPR(input); !errors.Is(err, f.runs.savePRErr) {
		t.Fatalf("err = %v, want %v", err, f.runs.savePRErr)
	}
	f.runs.savePRErr, f.github.openPR = nil, 101
	res, err := f.createPR(input)
	mustSucceed(t, res, err)
	if !slices.Equal(f.runs.prs, record(f.run.ID, 101)) || len(f.github.prs) != 1 {
		t.Errorf("再開: records = %+v, 作った PR = %d", f.runs.prs, len(f.github.prs))
	}

	f = newPushFixture(t)
	f.pushed()
	res, err = f.createPR(input)
	mustSucceed(t, res, err)
	if !slices.Equal(f.runs.prs, record(f.run.ID, 101)) {
		t.Errorf("新しい PR: records = %+v", f.runs.prs)
	}

	f = newPushFixture(t)
	f.pushed()
	f.github.openPR = 7
	other := record(agentrun.NewID(), 7)
	f.runs.prs = slices.Clone(other)
	res, err = f.createPR(input)
	mustSucceed(t, res, err)
	if !slices.Equal(f.runs.prs, other) {
		t.Errorf("別の run の記録が変わった: %+v", f.runs.prs)
	}
}

func TestCreatePR_AppendsClosesKeyWhenMissing(t *testing.T) {
	f := newPushFixture(t)
	f.pushed()
	res, err := f.createPR(`{"repository":"acme/api","title":"ログイン画面","body":"直した。\nRefs MDPJ-20"}`)
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.github.prs) != 1 {
		t.Fatalf("prs = %+v", f.github.prs)
	}
	pr := f.github.prs[0]
	if pr.head != pushBranchName || pr.base != "main" || !strings.HasSuffix(pr.body, "\n\nCloses MDPJ-20") {
		t.Errorf("pr = %+v", pr)
	}
	if !strings.Contains(res.Content, "pull/101") || res.Summary != "acme/api に PR #101 を出した" {
		t.Errorf("res = %+v", res)
	}
}

func TestCreatePR_KeepsBodyWhenKeyPresent(t *testing.T) {
	f := newPushFixture(t)
	f.pushed()
	res, err := f.createPR(`{"repository":"acme/api","title":"t","body":"Closes MDPJ-20 を直した"}`)
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if got := f.github.prs[0].body; got != "Closes MDPJ-20 を直した" {
		t.Errorf("body = %q", got)
	}
}

// withIssue は run のタスクを GitHub の Issue(リポジトリ repoID の #12)から取り込んだものにする。
func (f *pushFixture) withIssue(t *testing.T, repoID int64) {
	t.Helper()
	src, err := task.NewIssueSource(repoID, "acme/api", 12, "https://github.com/acme/api/issues/12")
	if err != nil {
		t.Fatal(err)
	}
	v := f.deps.Tasks.(pushTasks).view
	v.Task.Issue, v.Task.HasIssue = src, true
	f.deps.Tasks = pushTasks{view: v}
	f.tools = appagentrun.NewTools(f.deps)
}

func TestCreatePR_ClosesImportedIssue(t *testing.T) {
	cases := []struct {
		name   string
		repoID int64 // 0 は取り込んでいないタスク
		input  string
		want   string
	}{
		{"同じリポジトリの Issue を閉じる", 101, `{"repository":"acme/api","title":"t","body":"直した"}`, "直した\n\nCloses MDPJ-20 (Close #12)"},
		{"別のリポジトリの Issue は閉じない", 103, `{"repository":"acme/api","title":"t","body":"直した"}`, "直した\n\nCloses MDPJ-20"},
		{"取り込んでいないタスク", 0, `{"repository":"acme/api","title":"t","body":"直した"}`, "直した\n\nCloses MDPJ-20"},
		{"Closes の行だけの本文は Close #n を付けて書き換える", 101, `{"repository":"acme/api","title":"t","body":"直した\n\nCloses MDPJ-20"}`, "直した\n\nCloses MDPJ-20 (Close #12)"},
		{"小文字の closes の行も書き換える", 101, `{"repository":"acme/api","title":"t","body":"closes mdpj-20\n直した"}`, "Closes MDPJ-20 (Close #12)\n直した"},
		{"キーが説明文に出るだけなら末尾に足す", 101, `{"repository":"acme/api","title":"t","body":"MDPJ-20 の本文に従った"}`, "MDPJ-20 の本文に従った\n\nCloses MDPJ-20 (Close #12)"},
		{"Fixes #12 があっても閉じる行は 1 つにする", 101, `{"repository":"acme/api","title":"t","body":"Closes MDPJ-20\nfixes #12"}`, "Closes MDPJ-20 (Close #12)\nfixes #12"},
		{"タイトルで Closes を書き本文が空なら末尾に足す", 101, `{"repository":"acme/api","title":"Closes MDPJ-20","body":""}`, "Closes MDPJ-20 (Close #12)"},
		{"本文が空なら Closes の行だけにする", 101, `{"repository":"acme/api","title":"t","body":""}`, "Closes MDPJ-20 (Close #12)"},
		{"書き換え済みの行があれば足さない", 101, `{"repository":"acme/api","title":"t","body":"直した\n\nCloses MDPJ-20 (Close #12)"}`, "直した\n\nCloses MDPJ-20 (Close #12)"},
		{"Closes の行が 2 つあれば 1 つにする", 101, `{"repository":"acme/api","title":"t","body":"直した\nCloses MDPJ-20\nCloses MDPJ-20"}`, "直した\nCloses MDPJ-20 (Close #12)"},
		{"文中の Closes キーは行ではないので末尾に足す", 101, `{"repository":"acme/api","title":"t","body":"Closes MDPJ-20 を直した"}`, "Closes MDPJ-20 を直した\n\nCloses MDPJ-20 (Close #12)"},
		{"前後と間の空白があっても書き換える", 101, `{"repository":"acme/api","title":"t","body":"  closes   MDPJ-20  \n直した"}`, "Closes MDPJ-20 (Close #12)\n直した"},
		{"ほかのキーの Closes 行は書き換えない", 101, `{"repository":"acme/api","title":"t","body":"Closes XYZ-9"}`, "Closes XYZ-9\n\nCloses MDPJ-20 (Close #12)"},
		{"行末の CR は残す", 101, `{"repository":"acme/api","title":"t","body":"直した\r\nCloses MDPJ-20\r\n"}`, "直した\r\nCloses MDPJ-20 (Close #12)\r\n"},
		{"取り込んでいないタスクで Closes の行があればそのまま", 0, `{"repository":"acme/api","title":"t","body":"直した\n\nCloses MDPJ-20"}`, "直した\n\nCloses MDPJ-20"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newPushFixture(t)
			f.pushed()
			if c.repoID != 0 {
				f.withIssue(t, c.repoID)
			}
			res, err := f.createPR(c.input)
			if err != nil || res.IsError {
				t.Fatalf("res = %+v, err = %v", res, err)
			}
			if got := f.github.prs[0].body; got != c.want {
				t.Errorf("body = %q, want %q", got, c.want)
			}
		})
	}
}

func TestCreatePR_RejectsBadTitle(t *testing.T) {
	f := newPushFixture(t)
	f.pushed()
	for _, title := range []string{"", "   ", strings.Repeat("あ", 257)} {
		in, _ := json.Marshal(map[string]string{"repository": "acme/api", "title": title})
		res, err := f.createPR(string(in))
		if !failsAsTool(res, err) {
			t.Errorf("title %q: res = %+v, err = %v", title, res, err)
		}
	}
	if len(f.github.prs) != 0 {
		t.Error("不正なタイトルで PR を作った")
	}
}

// checkout した PR のブランチには、GitHub の先頭の上にコミットを作り直して ref を進める(新しいブランチは作らない)。
// 記録の先頭は push した先頭になり、ずれた回数は 0 のまま。
func TestPushPR_PushesOnTopOfHead(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")

	res := f.mustPush(t)

	head := f.github.branches[prBranch].HeadSHA
	if !slices.Equal(f.github.refCalls, []string{"update " + prBranch}) {
		t.Errorf("refCalls = %v", f.github.refCalls)
	}
	if len(f.github.created) != 1 || !slices.Equal(f.github.created[0].Parents, []string{h1}) {
		t.Errorf("created = %+v", f.github.created)
	}
	// push した PR のブランチには、run が push した印が付く(自動レビューの候補にするため)。
	want := []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: head, PushedByRun: true}}
	if !slices.Equal(f.runs.branches, want) {
		t.Errorf("branches = %+v, want %+v", f.runs.branches, want)
	}
	if _, ok := f.github.branches[pushBranchName]; ok {
		t.Error("PR のブランチがあるのに新しいブランチを作った")
	}
	if res.Summary != "acme/api の "+prBranch+" に 1 個のコミットを push した" || f.sandbox.head != head {
		t.Errorf("summary = %q, sandbox head = %s", res.Summary, f.sandbox.head)
	}
}

// checkout の後に人が PR のブランチを進めていたら、push せずに取り直しを求め、ずれた回数を記録する。
func TestPushPR_HeadMovedSinceCheckout(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.movePRHead(f.world.commit([]string{h1}, map[string]*gitFile{"go.sum": f.world.file("x\n")}, "人が足した\n"))

	if msg := f.mustFail(t); !strings.Contains(msg, "checkout_pull_request") {
		t.Errorf("msg = %s", msg)
	}
	if b := f.runs.branches[0]; b.HeadMoves != 1 || b.ExpectedHead != h1 {
		t.Errorf("branch = %+v, want 1 move with ExpectedHead %s", b, h1)
	}
}

// 人が先頭を古いコミット(作業場所の HEAD の祖先)に戻していても、記録の先頭と違うので push しない(落とされたコミットを
// push し直さない)。
func TestPushPR_HeadMovedBackToAncestor(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.movePRHead(f.base)

	if msg := f.mustFail(t); !strings.Contains(msg, "checkout_pull_request") {
		t.Errorf("msg = %s", msg)
	}
	if b := f.runs.branches[0]; b.HeadMoves != 1 || b.ExpectedHead != h1 || f.github.branches[prBranch].HeadSHA != f.base {
		t.Errorf("branch = %+v, GitHub head = %s", b, f.github.branches[prBranch].HeadSHA)
	}
}

// 先頭が前のコミットに戻り、作業場所もそこに戻してツリーが同じでも、push 済みとして記録の先頭を戻さない(戻すと、次の
// push で落とされたコミットを push し直せる)。
func TestPushPR_SameTreeAfterHeadMovedBackIsNotPushed(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.movePRHead(f.base)
	f.sandbox.head = f.base

	if msg := f.mustFail(t); !strings.Contains(msg, "checkout_pull_request") {
		t.Errorf("msg = %s", msg)
	}
	if b := f.runs.branches[0]; b.HeadMoves != 1 || b.ExpectedHead != h1 {
		t.Errorf("branch = %+v, want 1 move with ExpectedHead %s", b, h1)
	}
}

// 2 回続けて先頭が変わっていたら、2 回目でこの PR への push をやめる。その後は、先頭が記録のままでも、作業場所の
// ツリーが GitHub と同じでも断る。
func TestPushPR_GivesUpAfterTwoMoves(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	h2 := f.world.commit([]string{h1}, map[string]*gitFile{"go.sum": f.world.file("x\n")}, "人が足した\n")
	f.movePRHead(h2)
	f.mustFail(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.movePRHead(f.world.commit([]string{h2}, map[string]*gitFile{"go.sum": f.world.file("y\n")}, "人がまた足した\n"))

	if msg := f.mustFail(t); !strings.Contains(msg, "push はやめます") {
		t.Errorf("2 回目: msg = %s", msg)
	}
	if b := f.runs.branches[0]; b.HeadMoves != 2 {
		t.Errorf("branch = %+v, want 2 moves", b)
	}

	f.movePRHead(h2)
	if msg := f.mustFail(t); !strings.Contains(msg, "push はやめます") {
		t.Errorf("先頭が記録のまま: msg = %s", msg)
	}
	f.sandbox.head = h2
	if msg := f.mustFail(t); !strings.Contains(msg, "push はやめます") {
		t.Errorf("ツリーが同じ: msg = %s", msg)
	}
	if b := f.runs.branches[0]; b.HeadMoves != 2 || b.ExpectedHead != h2 {
		t.Errorf("やめた後に記録が変わった: %+v", b)
	}
}

// 1 回ずれた後に取り直して push が通れば、ずれた回数は 0 に戻る。
func TestPushPR_SuccessResetsMoves(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	h2 := f.world.commit([]string{h1}, map[string]*gitFile{"go.sum": f.world.file("x\n")}, "人が足した\n")
	f.movePRHead(h2)
	f.mustFail(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")

	f.mustPush(t)

	if b := f.runs.branches[0]; b.HeadMoves != 0 || b.ExpectedHead != f.github.branches[prBranch].HeadSHA {
		t.Errorf("branch = %+v", b)
	}
}

// checkout した直後に push しても(push するものが無い)、ずれた回数を 0 に戻さない。
func TestPushPR_NothingNewKeepsMoves(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: f.base, HeadMoves: 1}}
	f.mustCheckout(t)

	f.mustPush(t)

	if b := f.runs.branches[0]; b.HeadMoves != 1 || b.ExpectedHead != h1 || len(f.github.refCalls) != 0 {
		t.Errorf("branch = %+v, refCalls = %v", b, f.github.refCalls)
	}
}

// ref を動かした後、記録と作業場所を合わせる前に落ちて呼び直したら(GitHub の先頭は記録の先頭から進んでいて、ツリーが
// 作業場所と同じ)、push 済みとして返し、記録の先頭を GitHub の先頭にする(ずれとして数えない)。
func TestPushPR_RerunAfterRefMoved(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	local := f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.mustPush(t)
	pushed := f.github.branches[prBranch].HeadSHA
	f.runs.branches[0].ExpectedHead = h1
	f.sandbox.head = local
	created, refs := len(f.github.created), len(f.github.refCalls)

	res := f.mustPush(t)

	if !strings.Contains(res.Content, "push 済み") || len(f.github.created) != created || len(f.github.refCalls) != refs {
		t.Errorf("content = %s, created = %d, refCalls = %v", res.Content, len(f.github.created)-created, f.github.refCalls[refs:])
	}
	if b := f.runs.branches[0]; b.ExpectedHead != pushed || b.HeadMoves != 0 {
		t.Errorf("branch = %+v, want ExpectedHead %s", b, pushed)
	}
	if f.sandbox.head != pushed {
		t.Error("作業場所を GitHub の先頭に合わせていない")
	}
}

func TestPushPR_ClosedSinceCheckout(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	h := f.github.heads[7]
	h.State = github.PRStateClosed
	f.github.heads[7] = h

	if msg := f.mustFail(t); !strings.Contains(msg, "開いていません") {
		t.Errorf("msg = %s", msg)
	}
}

func TestPushPR_UnlinkedSinceCheckout(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.prs.views = []appgithub.PullRequestView{}

	if msg := f.mustFail(t); !strings.Contains(msg, "紐づいていない") {
		t.Errorf("msg = %s", msg)
	}
}

// PR のブランチが GitHub から消えていたら、新しいブランチとして作らずに断る。
func TestPushPR_BranchDeletedIsNotRecreated(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	delete(f.github.branches, prBranch)

	if msg := f.mustFail(t); !strings.Contains(msg, "新しいブランチは作りません") {
		t.Errorf("msg = %s", msg)
	}
	if _, ok := f.github.branches[prBranch]; ok {
		t.Error("消えた PR のブランチを作り直した")
	}
}

// 登録していない、紐づいた PR のリポジトリには、checkout した PR のブランチにだけ push できる(新しいブランチを切らない)。
func TestPush_UnregisteredRepoWithoutPRBranch(t *testing.T) {
	for name, recorded := range map[string][]agentrun.Branch{
		"記録なし":         nil,
		"run が切ったブランチ": {{Name: pushBranchName}},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := newPRBranchFixture(t)
			f.unregisterAPI()
			for i := range recorded {
				recorded[i].RunID, recorded[i].RepositoryID, recorded[i].FullName = f.run.ID, 101, "acme/api"
			}
			f.runs.branches = slices.Clone(recorded)
			f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")

			if msg := f.mustFail(t); !strings.Contains(msg, "checkout_pull_request") {
				t.Errorf("msg = %s", msg)
			}
			if !slices.Equal(f.runs.branches, recorded) {
				t.Errorf("branches = %+v", f.runs.branches)
			}
		})
	}
}

func TestPush_RefusedAfterCIRetriesExhausted(t *testing.T) {
	f := newPushFixture(t)
	f.run.CIFailures = 4
	f.runs.run.CIFailures = 4
	f.work(map[string]*gitFile{"a.go": f.world.file("x")}, "a\n")

	if msg := f.mustFail(t); !strings.Contains(msg, "直し直しの上限") {
		t.Errorf("msg = %s", msg)
	}
	if f.runs.claims != 0 || len(f.sandbox.cmds) != 0 {
		t.Error("上限に達したのに push を進めた")
	}
}

// PR のブランチで作業しているリポジトリでは、新しい PR を出さない。
func TestCreatePR_RefusesPullRequestBranch(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: h1}}

	res, err := f.createPR(`{"repository":"acme/api","title":"t","body":"b"}`)

	if !failsAsTool(res, err) || !strings.Contains(res.Content+fmt.Sprint(err), "PR #7 のブランチ") {
		t.Errorf("res = %+v, err = %v", res, err)
	}
	if len(f.github.prs) != 0 {
		t.Error("PR のブランチから新しい PR を出した")
	}
}

// ref を動かす直前(最後に確かめた後)に PR のブランチの先頭が先へ動いたら(UpdateRef が早送りでない)、rebase や
// push_branch の呼び直しでなく取り直しを求め、先頭のずれとして数える。ref は動かさない。
func TestPushPR_UpdateRefConflictAsksForCheckout(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	var moved string
	f.github.beforeUpdateRef = func() {
		moved = f.world.commit([]string{h1}, map[string]*gitFile{"go.sum": f.world.file("x\n")}, "人が足した\n")
		f.movePRHead(moved)
		f.github.beforeUpdateRef = nil
	}

	res, err := f.push()

	msg := refused(t, res, err)
	if !strings.Contains(msg, "checkout_pull_request") || strings.Contains(msg, "rebase") || strings.Contains(msg, "push_branch") {
		t.Errorf("msg = %s", msg)
	}
	if f.github.branches[prBranch].HeadSHA != moved {
		t.Errorf("ref を動かした: %s", f.github.branches[prBranch].HeadSHA)
	}
	if b := f.runs.branches[0]; b.HeadMoves != 1 || b.ExpectedHead != h1 {
		t.Errorf("branch = %+v, want 1 move with ExpectedHead %s", b, h1)
	}
}

// push の途中(コミットを作り直している間)に人が PR のブランチを古いコミットに戻したら、ref を動かす前に読み直して
// 気づき、push しない(戻した後の先頭からも早送りになるので、UpdateRef に任せると落とされたコミットが戻る)。
func TestPushPR_HeadResetDuringPushIsNotPushed(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.sandbox.override = func(args []string) (appagentrun.ExecResult, bool) {
		if len(args) > 3 && args[3] == "diff-tree" {
			f.movePRHead(f.base)
			f.sandbox.override = nil
		}
		return appagentrun.ExecResult{}, false
	}

	res, err := f.push()

	if msg := refused(t, res, err); !strings.Contains(msg, "checkout_pull_request") {
		t.Errorf("msg = %s", msg)
	}
	if f.github.branches[prBranch].HeadSHA != f.base || slices.Contains(f.github.refCalls, "update "+prBranch) {
		t.Errorf("ref を動かした: head = %s, refCalls = %v", f.github.branches[prBranch].HeadSHA, f.github.refCalls)
	}
	if b := f.runs.branches[0]; b.HeadMoves != 1 || b.ExpectedHead != h1 {
		t.Errorf("branch = %+v, want 1 move with ExpectedHead %s", b, h1)
	}
}

// checkout した後に、依頼者が PR のリポジトリを登録したプロジェクトから外れていたら(タスクを移した)、PR のブランチへ
// push しない。
func TestPushPR_RepoHiddenFromRequesterSinceCheckout(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	f.unregisterAPI()
	f.mustCheckout(t)
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.hideAPI()

	if msg := f.mustFail(t); !strings.Contains(msg, "登録されておらず") || strings.Contains(msg, "見られない") {
		t.Errorf("msg = %s", msg)
	}
}

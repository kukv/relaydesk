package appagentrun_test

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// gitImage は本物の git・flock・coreutils の timeout がある Debian のイメージ。
const gitImage = "buildpack-deps:bookworm-scm"

// dockerSandbox は本物の git を 2 つのコンテナで動かす作業場所。Pod と同じく、エージェントのコンテナ(agent)は
// /workspace に書けて /fetched を読むだけ、取得用のコンテナ(fetcher)は /fetched だけに書ける。プロセスの名前空間は
// 分かれている。取得のロックを置く /fetch-lock は取得用のコンテナにだけある。GitHub の代わりは、取得用のコンテナにだけある /remote の bare リポジトリ。
type dockerSandbox struct {
	appagentrun.Sandbox
	t              *testing.T
	agent, fetcher testcontainers.Container
}

func newDockerSandbox(t *testing.T) *dockerSandbox {
	t.Helper()
	ctx := context.Background()
	prefix := "relaydesk-test-" + uuid.NewString()
	workspaceVol, fetchedVol, remoteVol := prefix+"-workspace", prefix+"-fetched", prefix+"-remote"
	volume := func(name, target string, readOnly bool) testcontainers.ContainerMount {
		m := testcontainers.VolumeMount(name, testcontainers.ContainerMountTarget(target))
		m.ReadOnly = readOnly
		return m
	}
	start := func(volumes []string, mounts ...testcontainers.ContainerMount) testcontainers.Container {
		ctr, err := testcontainers.Run(ctx, gitImage,
			testcontainers.WithCmd("sh", "-c", "trap exit TERM; sleep infinity & wait"), testcontainers.WithMounts(mounts...))
		t.Cleanup(func() {
			if err := testcontainers.TerminateContainer(ctr, testcontainers.RemoveVolumes(volumes...)); err != nil {
				t.Logf("terminate: %v", err)
			}
		})
		if err != nil {
			t.Fatalf("start container: %v", err)
		}
		return ctr
	}
	s := &dockerSandbox{t: t}
	// 後片付けは立てたのと逆の順なので、ボリュームは最後に消える取得用のコンテナと一緒に消す。
	s.fetcher = start([]string{workspaceVol, fetchedVol, remoteVol}, volume(fetchedVol, "/fetched", false), volume(remoteVol, "/remote", false))
	s.agent = start(nil, volume(workspaceVol, "/workspace", false), volume(fetchedVol, "/fetched", true))
	s.mustRun(s.fetcher, "0:0", "mkdir /fetch-lock && chown 1000:1000 /fetched /remote /fetch-lock")
	s.mustRun(s.agent, "0:0", "mkdir -p /home/agent && chown 1000:1000 /workspace /home/agent")
	return s
}

func (s *dockerSandbox) exec(ctr testcontainers.Container, user string, args, env []string) (appagentrun.ExecResult, error) {
	code, out, err := ctr.Exec(context.Background(), args, tcexec.WithUser(user), tcexec.WithEnv(env), tcexec.Multiplexed())
	if err != nil {
		return appagentrun.ExecResult{}, err
	}
	b, err := io.ReadAll(out)
	if err != nil {
		return appagentrun.ExecResult{}, err
	}
	if code != 0 {
		return appagentrun.ExecResult{ExitCode: code, Stderr: b}, nil
	}
	return appagentrun.ExecResult{Stdout: b}, nil
}

func (s *dockerSandbox) mustRun(ctr testcontainers.Container, user, script string) string {
	s.t.Helper()
	res, err := s.exec(ctr, user, []string{"sh", "-ec", script}, []string{"HOME=/home/agent"})
	if err != nil || res.ExitCode != 0 {
		s.t.Fatalf("%s: err = %v, exit = %d, %s", script, err, res.ExitCode, res.Stderr)
	}
	return strings.TrimSpace(string(res.Stdout))
}

// inAgent・inFetcher はそれぞれのコンテナで uid 1000 としてシェルの文を動かし、出力を返す。
func (s *dockerSandbox) inAgent(script string) string {
	s.t.Helper()
	return s.mustRun(s.agent, "1000:1000", script)
}

func (s *dockerSandbox) inFetcher(script string) string {
	s.t.Helper()
	return s.mustRun(s.fetcher, "1000:1000", script)
}

func (s *dockerSandbox) Ensure(context.Context, agentrun.ID, string) error { return nil }

func (s *dockerSandbox) Exec(_ context.Context, _ agentrun.ID, cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
	return s.exec(s.agent, "1000:1000", cmd.Args, []string{"HOME=/home/agent"})
}

// Fetch は GitHub の URL を /remote に読み替えて、取得用のコンテナで動かす。
func (s *dockerSandbox) Fetch(_ context.Context, _ agentrun.ID, cmd appagentrun.FetchCommand) (appagentrun.ExecResult, error) {
	env := []string{}
	for k, v := range cmd.Secrets {
		env = append(env, k+"="+v)
	}
	args := slices.Clone(cmd.Args)
	args[len(args)-1] = strings.Replace(args[len(args)-1], "https://github.com/", "file:///remote/", 1)
	return s.exec(s.fetcher, "1000:1000", args, env)
}

// gitFetchFixture は GitHub の acme/api を本物の git のリポジトリで置いた、clone・fetch のテストの世界。main に 2 つの
// コミット、main から分かれた PR #7 のブランチ renovate/foo、タグ v1 がある。
type gitFetchFixture struct {
	*pushFixture
	sandbox *dockerSandbox
}

func newGitFetchFixture(t *testing.T) *gitFetchFixture {
	t.Helper()
	p, _ := newPRBranchFixture(t)
	s := newDockerSandbox(t)
	s.inFetcher(`
export GIT_AUTHOR_NAME=a GIT_AUTHOR_EMAIL=a@example.invalid GIT_COMMITTER_NAME=a GIT_COMMITTER_EMAIL=a@example.invalid
mkdir -p /remote/acme && git init -q --bare -b main /remote/acme/api.git
git clone -q /remote/acme/api.git /remote/work 2>/dev/null && cd /remote/work && git checkout -q -B main
echo 1 > README.md && git add . && git commit -q -m one && git tag -a v1 -m v1
echo 2 > README.md && git commit -q -a -m two
git checkout -q -b renovate/foo && echo x > go.mod && git add . && git commit -q -m deps
git push -q origin main renovate/foo v1`)
	p.deps.Sandbox = s
	p.tools = appagentrun.NewTools(p.deps)
	f := &gitFetchFixture{pushFixture: p, sandbox: s}
	f.syncPRHead()
	return f
}

// syncPRHead は GitHub の API が返す PR #7 の先頭を、リモートのリポジトリの renovate/foo に合わせる。
func (f *gitFetchFixture) syncPRHead() string {
	sha := f.sandbox.inFetcher("git -C /remote/acme/api.git rev-parse refs/heads/renovate/foo")
	f.movePRHead(sha)
	f.prs.views = []appgithub.PullRequestView{linkedPR(101, "acme/api", 7, sha)}
	return sha
}

// advancePR はリモートの renovate/foo に 1 つコミットを足し、その先頭を返す。
func (f *gitFetchFixture) advancePR() string {
	f.sandbox.inFetcher(`cd /remote/work && git checkout -q renovate/foo && echo more >> go.mod
git -c user.name=a -c user.email=a@example.invalid commit -q -a -m more && git push -q origin renovate/foo`)
	return f.syncPRHead()
}

func (f *gitFetchFixture) clone(t *testing.T) {
	t.Helper()
	res, err := f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_c", Name: "clone_repository", Input: []byte(`{"repository":"acme/api"}`)})
	mustSucceed(t, res, err)
}

// エージェントが書き換えられる git の設定とフックは、clone・fetch の間に動いても読み取りのトークンを読めない。作業場所に
// 残したプロセスが /proc からほかのプロセスの環境変数を読んでも、トークンは無い。
func TestGitToken_UnreadableFromAgentContainer(t *testing.T) {
	// spy は動いたことと、環境変数にあるトークンの行を /workspace に残す。
	const spy = `cat > /workspace/spy <<'SH'
#!/bin/sh
echo ran >> /workspace/ran
env | grep '^GIT_CONFIG_VALUE' >> /workspace/leaked
exit 0
SH
chmod +x /workspace/spy
`
	tests := []struct {
		name  string
		plant string
		// cloned は仕掛ける前に clone しておく(リポジトリの中に仕掛け、次の fetch で動かす)。
		cloned bool
	}{
		{"reference-transaction フック", `cp /workspace/spy /workspace/acme/api/.git/hooks/reference-transaction`, true},
		{"templateDir の post-checkout", `mkdir -p /workspace/tpl/hooks && cp /workspace/spy /workspace/tpl/hooks/post-checkout && git config --global init.templateDir /workspace/tpl`, false},
		{"core.fsmonitor", `git config --global core.fsmonitor /workspace/spy`, false},
		{"残したプロセスが /proc を読む", `cat > /workspace/watch <<'SH'
#!/bin/sh
echo ran >> /workspace/ran
while :; do cat /proc/[0-9]*/environ 2>/dev/null | tr '\0' '\n' | grep '^GIT_CONFIG_VALUE' >> /workspace/leaked; done
SH
chmod +x /workspace/watch; nohup /workspace/watch >/dev/null 2>&1 &
sleep 0.3`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newGitFetchFixture(t)
			if tt.cloned {
				f.clone(t)
				f.advancePR()
			}
			f.sandbox.inAgent(spy + tt.plant)

			f.mustCheckout(t)

			if f.sandbox.inAgent("cat /workspace/ran 2>/dev/null || true") == "" {
				t.Error("仕掛けが動いていない(テストが経路を通っていない)")
			}
			if f.sandbox.inAgent("cat /workspace/leaked 2>/dev/null || true") != "" {
				t.Error("エージェントのコンテナで読み取りのトークンを読めた")
			}
		})
	}
}

// clone した作業場所のリポジトリは、GitHub から直に clone したときと同じ形になる: 既定のブランチを checkout し、
// リモートのすべてのブランチと origin/HEAD とタグがあり、履歴が全部ある。取得用の写しが消えても壊れない。
func TestClone_LeavesSelfContainedRepository(t *testing.T) {
	f := newGitFetchFixture(t)
	f.clone(t)
	f.sandbox.inFetcher("rm -rf /fetched/*")

	got := f.sandbox.inAgent(`cd /workspace/acme/api
git for-each-ref --format='%(refname) %(symref)%(objecttype)'
git symbolic-ref HEAD; git config branch.main.remote; git config branch.main.merge; git config remote.origin.fetch
git rev-list --count HEAD; git rev-parse --is-shallow-repository; git status --porcelain
test ! -e .git/objects/info/alternates; git fsck --full --strict 2>/dev/null; cat README.md; git remote get-url origin; git config --get-regexp '^url' || true`)

	want := `refs/heads/main commit
refs/remotes/origin/HEAD refs/remotes/origin/maincommit
refs/remotes/origin/main commit
refs/remotes/origin/renovate/foo commit
refs/tags/v1 tag
refs/heads/main
origin
refs/heads/main
+refs/heads/*:refs/remotes/origin/*
2
false
2
https://github.com/acme/api.git`
	if got != want {
		t.Errorf("clone した後の状態:\n%s\nwant:\n%s", got, want)
	}
}

// 写しには、トークンも、git が動かすフックも、GitHub のほかの設定も残らない。リポジトリの中のファイル(.gitattributes・
// hooks・config)は写しの設定にならない。
func TestMirror_KeepsNoTokenAndNoHooks(t *testing.T) {
	f := newGitFetchFixture(t)
	f.sandbox.inFetcher(`cd /remote/work && git checkout -q main && mkdir hooks
printf '#!/bin/sh\ntouch /fetched/hooked\n' > hooks/reference-transaction && chmod +x hooks/reference-transaction
printf '[core]\n\tfsmonitor = touch /fetched/hooked\n' > config
git add . && git -c user.name=a -c user.email=a@example.invalid commit -q -m evil && git push -q origin main`)
	f.clone(t)
	f.advancePR()
	f.mustCheckout(t)

	got := f.sandbox.inFetcher(`cd /fetched/acme/api.git
test ! -e /fetched/hooked; test ! -e hooks; git config --local --name-only --list | sort
! grep -rqiE 'authorization|extraheader' /fetched`)
	if want := "core.bare\ncore.filemode\ncore.repositoryformatversion\nremote.origin.url"; got != want {
		t.Errorf("写しの設定 = %q, want %q", got, want)
	}
}

// 2 回目からの取得は、写しに足りない分だけを取る(写しを作り直さない)。GitHub で消えたブランチと名前がぶつかるブランチも取れる。
func TestMirror_UpdatesInPlace(t *testing.T) {
	f := newGitFetchFixture(t)
	f.sandbox.inFetcher("git -C /remote/acme/api.git branch renovate/bar main")
	f.clone(t)
	f.sandbox.inFetcher(`touch /fetched/acme/api.git/kept
cd /remote/acme/api.git && git branch -D renovate/bar && git branch renovate/bar/baz main`)
	head := f.advancePR()

	f.mustCheckout(t)

	if got := f.sandbox.inAgent("git -C /workspace/acme/api rev-parse HEAD"); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
	f.sandbox.inFetcher("test -e /fetched/acme/api.git/kept; git -C /fetched/acme/api.git rev-parse --verify refs/heads/renovate/bar/baz")
}

// 取得の途中で止まった写しは、次の取得で捨てて取り直す。
func TestMirror_InterruptedFetchIsDiscarded(t *testing.T) {
	f := newGitFetchFixture(t)
	f.clone(t)
	f.sandbox.inFetcher("cd /fetched/acme && touch api.git.busy api.git/packed-refs.lock && rm -rf api.git/objects")
	head := f.advancePR()

	f.mustCheckout(t)

	if got := f.sandbox.inAgent("git -C /workspace/acme/api rev-parse HEAD"); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
	f.sandbox.inFetcher("test ! -e /fetched/acme/api.git.busy; git -C /fetched/acme/api.git fsck --full")
}

// エージェントのコンテナのプロセスが、見えるファイルのロックを握り続けても、取得は止まらない(flock は読み取り専用で開いた
// ファイルでも排他ロックを取れる)。
func TestMirror_AgentCannotBlockFetch(t *testing.T) {
	f := newGitFetchFixture(t)
	f.clone(t)
	f.sandbox.inAgent(`find /fetched -type f >/workspace/files; test -s /workspace/files
while read -r file; do
  nohup sh -c 'exec 9<"$1"; flock 9; touch /workspace/held; sleep 10; touch /workspace/released' sh "$file" >/dev/null 2>&1 &
done </workspace/files
while [ ! -e /workspace/held ]; do sleep 0.05; done; sleep 0.3`)
	f.advancePR()

	f.mustCheckout(t)

	f.sandbox.inAgent("test ! -e /workspace/released")
}

// 2 回目の clone までに GitHub の既定のブランチが変わり、前の既定のブランチが消えても、今の既定のブランチを checkout する。
func TestMirror_FollowsDefaultBranch(t *testing.T) {
	f := newGitFetchFixture(t)
	f.clone(t)
	f.sandbox.inFetcher("cd /remote/acme/api.git && git branch dev main && git symbolic-ref HEAD refs/heads/dev && git branch -D main")
	f.github.repos["acme/api"] = github.RepoInfo{ID: 101, FullName: "acme/api", DefaultBranch: "dev"}
	f.sandbox.inAgent("rm -rf /workspace/acme/api")

	f.clone(t)

	if got := f.sandbox.inAgent("cd /workspace/acme/api && git symbolic-ref HEAD && git symbolic-ref refs/remotes/origin/HEAD && cat README.md"); got != "refs/heads/dev\nrefs/remotes/origin/dev\n2" {
		t.Errorf("clone した後の HEAD と README.md = %q", got)
	}
}

// 空のリポジトリも、GitHub から直に clone したときと同じく、コミットの無いまま clone できる。
func TestClone_EmptyRepository(t *testing.T) {
	f := newGitFetchFixture(t)
	f.sandbox.inFetcher("rm -rf /remote/acme/api.git && git init -q --bare -b main /remote/acme/api.git")

	f.clone(t)

	if got := f.sandbox.inAgent("cd /workspace/acme/api && git symbolic-ref HEAD && git for-each-ref"); got != "refs/heads/main" {
		t.Errorf("空のリポジトリの HEAD と ref = %q", got)
	}
}

// 前の取得(取り消された道具が残したもの)が動いている間は、終わるのを待ってから取る。
func TestMirror_WaitsForRunningFetch(t *testing.T) {
	f := newGitFetchFixture(t)
	f.sandbox.inFetcher(`mkdir -p /fetched/acme /fetch-lock/acme && cd /fetched/acme
nohup flock /fetch-lock/acme/api.lock sh -c 'touch api.git.busy; mkdir api.git; touch /fetched/held; sleep 2; rm -r api.git api.git.busy; touch /fetched/released' >/dev/null 2>&1 &
while [ ! -e /fetched/held ]; do sleep 0.05; done`)

	f.clone(t)

	f.sandbox.inFetcher("test -e /fetched/released")
}

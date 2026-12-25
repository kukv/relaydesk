package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// prBranch はタスクに紐づいた acme/api#7 の head のブランチ。
const prBranch = "renovate/foo"

// newPRBranchFixture は push の世界に、タスクに紐づいた acme/api#7(head renovate/foo)を足し、その先頭 h1 を返す。
// GitHub の renovate/foo の先頭は main から続く h1 で、作業場所の HEAD はまだ main の先頭。
func newPRBranchFixture(t *testing.T) (*pushFixture, string) {
	t.Helper()
	f := newPushFixture(t)
	h1 := f.world.commit([]string{f.base}, map[string]*gitFile{"go.mod": f.world.file("module x\n")}, "deps を上げる\n")
	f.github.branches[prBranch] = github.BranchInfo{Name: prBranch, HeadSHA: h1}
	f.github.heads = map[int]github.PullRequestHead{7: {
		Number: 7, URL: "https://github.com/acme/api/pull/7", State: github.PRStateOpen,
		HeadRef: prBranch, HeadSHA: h1, HeadRepositoryID: 101, BaseRepositoryID: 101,
	}}
	f.prs.views = []appgithub.PullRequestView{linkedPR(101, "acme/api", 7, h1)}
	return f, h1
}

func (f *pushFixture) checkout(input string) (agentrun.ToolResult, error) {
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_co", Name: "checkout_pull_request", Input: json.RawMessage(input)})
}

// mustCheckout は acme/api#7 の checkout が成功することを確かめる。
func (f *pushFixture) mustCheckout(t *testing.T) agentrun.ToolResult {
	t.Helper()
	res, err := f.checkout(`{"repository":"acme/api","number":7}`)
	mustSucceed(t, res, err)
	return res
}

// movePRHead は人が PR のブランチの先頭を sha に動かしたことにする(GitHub のブランチと PR の head)。
func (f *pushFixture) movePRHead(sha string) {
	f.github.branches[prBranch] = github.BranchInfo{Name: prBranch, HeadSHA: sha}
	h := f.github.heads[7]
	h.HeadSHA = sha
	f.github.heads[7] = h
}

// refused は道具が is_error になる(Executor が is_error にするドメインエラーを含む)ことを確かめ、モデルに返る文を返す。
func refused(t *testing.T, res agentrun.ToolResult, err error) string {
	t.Helper()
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

// 紐づいた PR を checkout すると、作業場所の HEAD が GitHub の PR の先頭になり、その先頭を PR のブランチの記録に残す。
// fetch はリポジトリ 1 つの読み取りのトークンで、取る先は作業場所の origin でなく GitHub から取った写しを直に渡す。
func TestCheckout_ChecksOutLinkedPR(t *testing.T) {
	f, h1 := newPRBranchFixture(t)

	res := f.mustCheckout(t)

	if f.sandbox.head != h1 {
		t.Errorf("作業場所の HEAD = %s, want %s", f.sandbox.head, h1)
	}
	want := []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: h1}}
	if !slices.Equal(f.runs.branches, want) {
		t.Errorf("branches = %+v, want %+v", f.runs.branches, want)
	}
	if res.Summary != "acme/api の PR #7 を checkout した" || !strings.Contains(res.Content, "push_branch") || !strings.Contains(res.Content, h1) {
		t.Errorf("res = %+v", res)
	}
	var fetched bool
	for _, c := range f.sandbox.cmds {
		if slices.Contains(c.Args, "fetch") {
			fetched = true
			if want := []string{"git", "-C", "/workspace/acme/api", "fetch", "--no-tags", "--", "/fetched/acme/api.git", "+refs/heads/renovate/foo:refs/remotes/origin/renovate/foo"}; !slices.Equal(c.Args, want) {
				t.Errorf("fetch args = %v", c.Args)
			}
		}
	}
	if !fetched || len(f.sandbox.fetches) != 1 || len(f.sandbox.fetches[0].Secrets) == 0 {
		t.Error("PR のブランチを、読み取りのトークンで GitHub から取っていない")
	}
	for _, s := range f.github.scopes {
		if s.Write || !slices.Equal(s.RepositoryIDs, []int64{101}) {
			t.Errorf("scope = %+v", s)
		}
	}
	if !f.tools.External("checkout_pull_request") {
		t.Error("checkout_pull_request は GitHub と作業場所を使うので、トランザクションの外で動かす")
	}
}

func TestCheckout_RejectsFork(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	h := f.github.heads[7]
	h.HeadRepositoryID = 555
	f.github.heads[7] = h

	res, err := f.checkout(`{"repository":"acme/api","number":7}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "フォーク") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.runs.branches) != 0 || len(f.sandbox.cmds) != 0 {
		t.Errorf("フォークの PR で作業を進めた: branches = %+v, cmds = %d", f.runs.branches, len(f.sandbox.cmds))
	}
}

func TestCheckout_RejectsClosed(t *testing.T) {
	for _, state := range []github.PRState{github.PRStateClosed, github.PRStateMerged} {
		f, _ := newPRBranchFixture(t)
		h := f.github.heads[7]
		h.State = state
		f.github.heads[7] = h

		res, err := f.checkout(`{"repository":"acme/api","number":7}`)

		if msg := refused(t, res, err); !strings.Contains(msg, "開いていません") {
			t.Errorf("%s: msg = %s", state, msg)
		}
		if len(f.runs.branches) != 0 || len(f.sandbox.cmds) != 0 {
			t.Errorf("%s: 閉じた PR で作業を進めた", state)
		}
	}
}

// 紐づいていない PR は、登録したリポジトリのものでも GitHub を呼ばずに断る。
func TestCheckout_RejectsNotLinked(t *testing.T) {
	f, _ := newPRBranchFixture(t)

	res, err := f.checkout(`{"repository":"acme/api","number":9}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "紐づいた PR ではありません") {
		t.Errorf("msg = %s", msg)
	}
	if f.github.headReads != 0 || len(f.github.scopes) != 0 || len(f.sandbox.cmds) != 0 || len(f.runs.branches) != 0 {
		t.Error("紐づいていない PR で GitHub か作業場所を使った")
	}
}

// 紐づいた PR のリポジトリと、同じ名前で引いたリポジトリが別のもの(名前が別のリポジトリに移った)なら断る。
func TestCheckout_LinkedPRInOtherRepositoryUnderSameName(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	f.prs.views[0].PullRequest.Repository = 500

	res, err := f.checkout(`{"repository":"acme/api","number":7}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "別のリポジトリ") {
		t.Errorf("msg = %s", msg)
	}
	if f.github.headReads != 0 || len(f.sandbox.cmds) != 0 || len(f.runs.branches) != 0 {
		t.Error("別のリポジトリの PR で作業を進めた")
	}
}

// 1 つの run が 1 つのリポジトリで扱えるブランチは 1 つ。run が切ったブランチや別の PR のブランチを記録していれば断る。
func TestCheckout_RejectsSecondBranchInRepo(t *testing.T) {
	for name, recorded := range map[string]agentrun.Branch{
		"run が切ったブランチ": {Name: pushBranchName},
		"別の PR のブランチ":  {Name: "renovate/bar", PullRequest: 8, ExpectedHead: strings.Repeat("a", 40)},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := newPRBranchFixture(t)
			recorded.RunID, recorded.RepositoryID, recorded.FullName = f.run.ID, 101, "acme/api"
			f.runs.branches = []agentrun.Branch{recorded}

			res, err := f.checkout(`{"repository":"acme/api","number":7}`)

			if msg := refused(t, res, err); !strings.Contains(msg, recorded.Name) {
				t.Errorf("msg = %s", msg)
			}
			if !slices.Equal(f.runs.branches, []agentrun.Branch{recorded}) || len(f.sandbox.cmds) != 0 {
				t.Errorf("branches = %+v, cmds = %d", f.runs.branches, len(f.sandbox.cmds))
			}
		})
	}
}

// run が create_pull_request で出した自分の PR(紐づけは Closes。記録は run が切ったブランチ)は、作業場所が消えた後などに
// checkout し直せる。記録は run が切ったブランチのまま(PullRequest は 0)で、先頭を PR の先頭に合わせる。push は今までどおり
// 進み、push した先頭を記録する。
func TestCheckout_RunsOwnPR(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: h1}
	h := f.github.heads[7]
	h.HeadRef = pushBranchName
	f.github.heads[7] = h
	own := agentrun.Branch{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: pushBranchName}
	f.runs.branches = []agentrun.Branch{own}

	f.mustCheckout(t)

	if want := own.CheckedOut(h1); f.sandbox.head != h1 || !slices.Equal(f.runs.branches, []agentrun.Branch{want}) {
		t.Errorf("head = %s, branches = %+v, want %s and %+v", f.sandbox.head, f.runs.branches, h1, want)
	}
	f.work(map[string]*gitFile{"fix.go": f.world.file("package fix\n")}, "CI を直す\n")
	f.mustPush(t)
	pushed := f.github.branches[pushBranchName].HeadSHA
	if want := own.Pushed(pushed); !slices.Equal(f.github.refCalls, []string{"update " + pushBranchName}) || !slices.Equal(f.runs.branches, []agentrun.Branch{want}) {
		t.Errorf("refCalls = %v, branches = %+v, want %+v", f.github.refCalls, f.runs.branches, want)
	}
}

// 人が run の自分の PR のブランチを古いコミットに戻した後は push を断るが、その PR を checkout し直すと記録の先頭を PR の
// 今の先頭に合わせ直し、その先頭の上に作ったコミットは push できる(落とされたコミットは戻らない)。
func TestCheckout_RunsOwnPRAfterReset(t *testing.T) {
	f := newPushFixture(t)
	f.work(map[string]*gitFile{"a.go": f.world.file("a\n")}, "a\n")
	f.mustPush(t)
	a := f.github.branches[pushBranchName].HeadSHA
	f.work(map[string]*gitFile{"b.go": f.world.file("b\n")}, "b\n")
	f.mustPush(t)
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: a}
	f.github.heads = map[int]github.PullRequestHead{7: {
		Number: 7, URL: "https://github.com/acme/api/pull/7", State: github.PRStateOpen,
		HeadRef: pushBranchName, HeadSHA: a, HeadRepositoryID: 101, BaseRepositoryID: 101,
	}}
	f.prs.views = []appgithub.PullRequestView{linkedPR(101, "acme/api", 7, a)}
	f.work(map[string]*gitFile{"c.go": f.world.file("c\n")}, "c\n")
	f.mustFail(t)

	f.mustCheckout(t)

	want := agentrun.Branch{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: pushBranchName, ExpectedHead: a, PushedByRun: true}
	if f.sandbox.head != a || !slices.Equal(f.runs.branches, []agentrun.Branch{want}) {
		t.Errorf("head = %s, branches = %+v, want %s and %+v", f.sandbox.head, f.runs.branches, a, want)
	}
	f.work(map[string]*gitFile{"c.go": f.world.file("c\n")}, "c\n")
	f.mustPush(t)
	head := f.github.branches[pushBranchName].HeadSHA
	if last := f.github.created[len(f.github.created)-1]; !slices.Equal(last.Parents, []string{a}) {
		t.Errorf("created = %+v, want only c on top of %s", last, a)
	}
	if !f.world.ancestors(head)[a] || f.world.commits[head].parents[0] != a {
		t.Errorf("GitHub の先頭 %s が %s の上の 1 コミットでない", head, a)
	}
	if r := f.runs.branches[0]; r.ExpectedHead != head || r.PullRequest != 0 {
		t.Errorf("branch = %+v, want ExpectedHead %s", r, head)
	}
}

// fetch した先頭が GitHub の PR の先頭と違えば(読む間に動いた)、記録せずに取り直しを求める。
func TestCheckout_HeadMovedDuringFetch(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	h2 := f.world.commit([]string{h1}, map[string]*gitFile{"go.sum": f.world.file("x\n")}, "もう 1 つ\n")
	f.github.branches[prBranch] = github.BranchInfo{Name: prBranch, HeadSHA: h2}

	res, err := f.checkout(`{"repository":"acme/api","number":7}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "もう一度") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.runs.branches) != 0 || f.sandbox.head != f.base {
		t.Errorf("branches = %+v, head = %s", f.runs.branches, f.sandbox.head)
	}
}

// git のブランチ名として扱えない head の ref(- で始まると選択肢として読まれる)は、git を動かさずに断る。
func TestCheckout_RejectsBadBranchName(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	h := f.github.heads[7]
	h.HeadRef = "-x"
	f.github.heads[7] = h

	res, err := f.checkout(`{"repository":"acme/api","number":7}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "ブランチ名") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.sandbox.cmds) != 0 || len(f.runs.branches) != 0 {
		t.Errorf("cmds = %v, branches = %+v", f.sandbox.cmds, f.runs.branches)
	}
}

// 登録していない、紐づいた PR のリポジトリでも、既定のイメージで作業場所を立て、clone してから checkout する。
func TestCheckout_UnregisteredLinkedRepo(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.unregisterAPI()
	f.sandbox.uncloned = true

	f.mustCheckout(t)

	if !slices.Equal(f.sandbox.ensured, []string{defaultImage}) {
		t.Errorf("ensured = %v, want the default image", f.sandbox.ensured)
	}
	if f.sandbox.uncloned || f.sandbox.head != h1 {
		t.Errorf("clone して checkout していない: uncloned = %v, head = %s", f.sandbox.uncloned, f.sandbox.head)
	}
	if len(f.runs.branches) != 1 || f.runs.branches[0].PullRequest != 7 || f.runs.branches[0].ExpectedHead != h1 {
		t.Errorf("branches = %+v", f.runs.branches)
	}
}

// 先頭が 2 回続けて変わってこの PR への push をやめた後は、checkout し直させない。
func TestCheckout_AfterGivingUp(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: h1, HeadMoves: 2}}

	res, err := f.checkout(`{"repository":"acme/api","number":7}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "push はやめます") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.sandbox.cmds) != 0 || f.runs.branches[0].HeadMoves != 2 {
		t.Errorf("cmds = %d, branches = %+v", len(f.sandbox.cmds), f.runs.branches)
	}
}

// 取り直し(同じ PR の checkout)は、先頭を記録し直し、ずれた回数は残す。
func TestCheckout_AgainKeepsHeadMoves(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: f.base, HeadMoves: 1}}

	f.mustCheckout(t)

	if b := f.runs.branches[0]; b.ExpectedHead != h1 || b.HeadMoves != 1 {
		t.Errorf("branch = %+v, want ExpectedHead %s with 1 move", b, h1)
	}
}

func TestValidBranchName(t *testing.T) {
	for name, want := range map[string]bool{
		"renovate/foo": true, "feature/a-b_c.d": true, "v1.2": true, "依存/更新": true,
		"": false, "-x": false, "a..b": false, "a@{1}": false, "a b": false, "a\tb": false, "a\x7fb": false, "a\nb": false,
		"a~1": false, "a^": false, "a:b": false, "a?": false, "a*": false, "a[b": false, `a\b`: false,
		"/a": false, "a/": false, "a.lock": false,
	} {
		if got := appagentrun.ValidBranchName(name); got != want {
			t.Errorf("ValidBranchName(%q) = %v, want %v", name, got, want)
		}
	}
}

// 紐づいた PR のリポジトリが、依頼者の見られないプロジェクトにだけ登録されているとき(タスクを移して、依頼者が元の
// プロジェクトから外れた)は、clone も checkout もしない。
func TestCheckout_LinkedRepoHiddenFromRequester(t *testing.T) {
	f, _ := newPRBranchFixture(t)
	f.hideAPI()
	f.sandbox.uncloned = true

	res, err := f.checkout(`{"repository":"acme/api","number":7}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "登録されておらず") || strings.Contains(msg, "見られない") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.sandbox.cmds) != 0 || len(f.sandbox.ensured) != 0 || len(f.runs.branches) != 0 || !f.sandbox.uncloned {
		t.Errorf("断ったのに作業場所を使った: cmds = %v, ensured = %v, branches = %+v", f.sandbox.cmds, f.sandbox.ensured, f.runs.branches)
	}
}

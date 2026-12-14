package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func (f *pushFixture) waitForCI(input string) (agentrun.ToolResult, error) {
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_ci", Name: "wait_for_ci", Input: json.RawMessage(input)})
}

// PR のブランチの記録のあるリポジトリで呼ぶと、待つと決めたことを *CIWaitRequest で返す。待つ SHA は GitHub のブランチの
// 先頭で、記録の先頭(checkout のとき)や作業場所の HEAD ではない。PR の番号は GitHub の開いている PR のもの。
func TestWaitForCI_ReturnsRequest(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: h1}}
	const pushed = "0123456789abcdef0123456789abcdef01234567"
	f.github.branches[prBranch] = github.BranchInfo{Name: prBranch, HeadSHA: pushed}
	f.github.openPR = 7

	res, err := f.waitForCI(`{"repository":"acme/api"}`)

	var req *appagentrun.CIWaitRequest
	if !errors.As(err, &req) {
		t.Fatalf("res = %+v, err = %v, want *CIWaitRequest", res, err)
	}
	want := appagentrun.CIWaitRequest{RepositoryID: 101, FullName: "acme/api", SHA: pushed, PullRequest: 7}
	if *req != want {
		t.Errorf("request = %+v, want %+v", *req, want)
	}
	if len(f.sandbox.cmds) != 0 {
		t.Errorf("作業場所を使った: %d 回", len(f.sandbox.cmds))
	}
	if !f.tools.External("wait_for_ci") {
		t.Error("wait_for_ci は GitHub を呼ぶので、トランザクションの外で動かす")
	}
}

// run がこのリポジトリで push も checkout もしていなければ、待たずに push_branch を促す。
func TestWaitForCI_RequiresBranch(t *testing.T) {
	f := newPushFixture(t)
	f.github.openPR = 7

	res, err := f.waitForCI(`{"repository":"acme/api"}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "先に push_branch で push するか") {
		t.Errorf("msg = %s", msg)
	}
}

// run が切ったブランチに開いている PR が無ければ、待たずに create_pull_request を促す。
func TestWaitForCI_RequiresOpenPR(t *testing.T) {
	f := newPushFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: pushBranchName}}
	f.github.branches[pushBranchName] = github.BranchInfo{Name: pushBranchName, HeadSHA: f.base}

	res, err := f.waitForCI(`{"repository":"acme/api"}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "ブランチ "+pushBranchName+" に開いている PR がありません。先に create_pull_request") {
		t.Errorf("msg = %s", msg)
	}
}

// 渡された run(手の初めに読んだもの)のインストールが古くても(同じ応答の checkout_pull_request が初めて決めた)、run を
// 読み直して、決まったインストールで GitHub を呼ぶ。
func TestWaitForCI_UsesFreshInstallation(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: h1}}
	f.github.openPR = 7
	snapshot := f.run
	snapshot.InstallationID = 0

	_, err := f.tools.Run(context.Background(), snapshot, appagentrun.ToolCall{ID: "toolu_ci", Name: "wait_for_ci", Input: json.RawMessage(`{"repository":"acme/api"}`)})

	var req *appagentrun.CIWaitRequest
	if !errors.As(err, &req) || req.SHA != h1 || req.PullRequest != 7 {
		t.Fatalf("err = %v, want a request for %s on #7", err, h1)
	}
	if want := []int64{42, 42}; !slices.Equal(f.github.installations, want) {
		t.Errorf("installations = %v, want %v (the run's bound installation)", f.github.installations, want)
	}
}

// run のインストールがまだ決まっていなければ(clone も checkout もしていない)、GitHub を呼ばずに clone か checkout を促す。
func TestWaitForCI_RequiresInstallation(t *testing.T) {
	f := newPushFixture(t)
	f.runs.run.InstallationID = 0
	f.run.InstallationID = 0

	res, err := f.waitForCI(`{"repository":"acme/api"}`)

	if msg := refused(t, res, err); !strings.Contains(msg, "clone_repository") || !strings.Contains(msg, "checkout_pull_request") {
		t.Errorf("msg = %s", msg)
	}
	if len(f.github.installations) != 0 {
		t.Errorf("installations = %v, want no GitHub call", f.github.installations)
	}
}

// CI の直し直しの上限を超えた後は、GitHub を呼ばずに待たないことを伝える。上限は読み直した run の失敗の回数で決める
// (渡された run は手の初めに読んだもの)。
func TestWaitForCI_RefusedAfterCIRetriesExhausted(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.runs.branches = []agentrun.Branch{{RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Name: prBranch, PullRequest: 7, ExpectedHead: h1}}
	f.github.openPR = 7
	f.runs.run.CIFailures = agentrun.MaxCIRetries + 1

	res, err := f.waitForCI(`{"repository":"acme/api"}`)

	if req := (*appagentrun.CIWaitRequest)(nil); errors.As(err, &req) {
		t.Fatalf("上限を超えたのに待つと決めた: %+v", *req)
	}
	want := "CI の直し直しの上限(3 回)に達したので、これ以上 CI を待ちません。直せなかった理由を最後の応答に書いて終えてください。"
	if msg := refused(t, res, err); !strings.Contains(msg, want) {
		t.Errorf("msg = %s", msg)
	}
	if len(f.github.installations) != 0 {
		t.Errorf("installations = %v, want no GitHub call", f.github.installations)
	}
}

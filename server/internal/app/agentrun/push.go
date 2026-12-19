package appagentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

const (
	toolPushBranch        = "push_branch"
	toolCreatePullRequest = "create_pull_request"

	// maxPRTitleRunes は PR のタイトルの長さの上限(GitHub の上限は 256 文字)。
	maxPRTitleRunes = 256

	// maxBranchSuffix は空いているブランチ名を探す数(名前、名前-v2 … 名前-v20)。
	maxBranchSuffix = 20
	// maxPushBlobBytes は push できるファイルの大きさの上限。作業場所の Exec が出力を持つ上限(1 MiB。超えると末尾だけを
	// 持つ)以下にして、切れた中身を GitHub に送らない。
	maxPushBlobBytes = 1 << 20
	// maxPushCommits は 1 回の push で作り直すコミットの数の上限。
	maxPushCommits = 100
	// fetchTimeout は push の前後の fetch の時間。
	fetchTimeout = 10 * time.Minute
)

// 作業場所の git のファイルのモード。ファイル・実行できるファイル・シンボリックリンクだけを push する。
const (
	modeFile       = "100644"
	modeExecutable = "100755"
	modeSymlink    = "120000"
	modeGitlink    = "160000"
	modeNone       = "000000"
)

type pushInput struct {
	Repository *string `json:"repository"`
}

// pushTarget は push の宛先のブランチ。exists は GitHub にブランチの ref があるか、head はそのときの先頭。
type pushTarget struct {
	name   string
	exists bool
	head   github.BranchInfo
}

// sandboxCommit は作業場所で読んだコミット。
type sandboxCommit struct {
	sha, tree, parent string
	message           string
}

// pushBranch はエージェントが作業場所で作ったコミットを、agent が確かめてから GitHub の Git Data API で作り直し、
// ブランチを動かす。作業場所では git push をしない(書き込みのトークンは API の呼び出しの中でだけ取られ、この道具にも
// 作業場所にも現れない)。作業場所の出力は信じない: 宛先は DB とタスクから決め、ブランチの先頭と保護は GitHub から
// 読み、GitHub で作ったツリーが作業場所のコミットのツリーと同じかを確かめてから、最後に 1 回だけ ref を動かす。
// checkout した PR のブランチ(記録の PullRequest が 0 でない)には、GitHub のブランチの先頭が記録の先頭(checkout か前回の
// push のとき)のままのときだけ push する。run が切ったブランチには、GitHub の先頭が記録の先頭のままか、そこから先へ
// 進んだだけのときだけ push する(checkOwnHead)。どちらも push した先頭を記録する。
func (t *Tools) pushBranch(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in pushInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil {
		return "", "", toolInputError{msg: "repository が要ります"}
	}
	if r.CIRetriesExhausted() {
		return "", "", toolInputError{msg: fmt.Sprintf("CI の直し直しの上限(%d 回)に達したので、これ以上 push できません", agentrun.MaxCIRetries)}
	}
	w, registered, err := t.targetRepo(ctx, r, *in.Repository)
	if err != nil {
		return "", "", err
	}
	api, err := t.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	if err := t.claimPush(ctx, r, w); err != nil {
		return "", "", err
	}
	info, err := verifiedRepo(ctx, api, w)
	if err != nil {
		return "", "", err
	}
	target, branch, err := t.pushTarget(ctx, r, api, w, registered)
	if err != nil {
		return "", "", err
	}
	// 保護されたブランチかは、ブランチが GitHub にあるときだけ規則を読んで決める(新しいブランチは今までどおり保護なし。
	// 名前の規則は GitHub が ref を作るときに守らせる)。
	var rules []string
	if target.exists {
		if rules, err = api.BranchRules(ctx, w.InstallationID, w.FullName, target.name); err != nil {
			return "", "", err
		}
	}
	if err := agentrun.CheckPushTarget(target.name, info.DefaultBranch, github.GuardedBranch(target.head, rules)); err != nil {
		return "", "", err
	}
	if branch.GaveUp() {
		// やめた後は、先頭や作業場所によらず断る(下の再実行の確かめで記録を戻させない)。CheckHead はやめたことを伝える。
		_, err := branch.CheckHead(target.head.HeadSHA)
		return "", "", err
	}
	if !branch.IsPullRequest() && target.exists {
		// 下の再実行の確かめ(作業場所のツリーとの比較)より先に確かめる(作業場所の出力だけで記録の先頭を戻させない)。
		if err := checkOwnHead(ctx, api, w, branch, target.head.HeadSHA); err != nil {
			return "", "", err
		}
	}
	p := &pusher{t: t, api: api, run: r, repo: w, dir: repoDir(w.FullName), target: target}

	// 再実行: ref を動かした後に落ちていても、GitHub の先頭のツリーが作業場所と同じなら作業場所を合わせるだけにする。
	localTree, err := p.gitLine(ctx, "読み取り", "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return "", "", err
	}
	if target.exists {
		remoteTree, err := api.CommitTree(ctx, w.InstallationID, w.FullName, target.head.HeadSHA)
		if err != nil {
			return "", "", err
		}
		done := remoteTree == localTree
		switch {
		case done && branch.IsPullRequest():
			if done, err = t.pushedPR(ctx, r, api, w, branch, target.head.HeadSHA); err != nil {
				return "", "", err
			}
		case done && target.head.HeadSHA != branch.ExpectedHead:
			// run が切ったブランチの先頭は checkOwnHead で確かめてあるので、GitHub の先頭を push した先頭として記録する
			// (記録の先頭のままなら、push するものが無いだけなので記録を変えない)。
			if err := t.savePushed(ctx, r, branch, target.head.HeadSHA); err != nil {
				return "", "", err
			}
		}
		if done {
			note, err := p.syncSandbox(ctx)
			if err != nil {
				return "", "", err
			}
			return fmt.Sprintf("%s のブランチ %s は push 済みです(GitHub の先頭は %s)。%s", w.FullName, target.name, target.head.HeadSHA, note),
				w.FullName + " の " + target.name + " が push 済みであることを確かめた", nil
		}
	}
	if branch.IsPullRequest() {
		if err := t.checkPRHead(ctx, branch, target.head.HeadSHA); err != nil {
			return "", "", err
		}
	}

	base, err := p.base(ctx, info.DefaultBranch)
	if err != nil {
		return "", "", err
	}
	commits, err := p.commits(ctx, base)
	if err != nil {
		return "", "", err
	}
	head, err := p.recreate(ctx, base, commits)
	if err != nil {
		return "", "", err
	}
	if branch.IsPullRequest() {
		// 上の確かめからここまで(fetch・コミットの作り直し)の間に、人が先頭を古いコミットに戻していても、新しいコミットは
		// 戻した先頭からの早送りになり、UpdateRef が受けてしまう(落とされたコミットが戻る)。ref を動かす直前に読み直して
		// 確かめる。これで残る間は GitHub の往復 1 回ほどに狭まるが、無くすことはできない(GitHub の ref の更新は、元の
		// SHA を指定して比べてから入れ替える形にできない)。
		if err := t.recheckPRHead(ctx, api, w, branch); err != nil {
			return "", "", err
		}
	}
	if target.exists {
		err = api.UpdateRef(ctx, w.InstallationID, w.FullName, target.name, head)
		if errors.Is(err, domain.ErrConflict) && branch.IsPullRequest() {
			// 読み直した後に先へ進まれた。今の先頭でずれとして数え、取り直しを求める。
			if err := t.recheckPRHead(ctx, api, w, branch); err != nil {
				return "", "", err
			}
			return "", "", toolInputError{msg: "PR のブランチの先頭が push の途中で変わったので、push をやめました(ブランチは動かしていません)。" +
				"checkout_pull_request でもう一度取ってから、作業をやり直してください"}
		}
		if errors.Is(err, domain.ErrConflict) {
			return "", "", toolInputError{msg: "リモートのブランチが先に進んでいます。push_branch をもう一度呼ぶと、リモートの先頭を " +
				remoteRef(target.name) + " に取ります。その上に rebase してから push してください"}
		}
	} else {
		err = api.CreateRef(ctx, w.InstallationID, w.FullName, target.name, head)
	}
	if err != nil {
		return "", "", err
	}
	if err := t.savePushed(ctx, r, branch, head); err != nil {
		return "", "", err
	}
	note, err := p.syncSandbox(ctx)
	if err != nil {
		return "", "", err
	}
	content := fmt.Sprintf("%s のブランチ %s に %d 個のコミットを push しました(GitHub の先頭は %s)。"+
		"コミットは GitHub で作り直したので、コミットの SHA は作業場所で作ったものと変わります。%s",
		w.FullName, target.name, len(commits), head, note)
	return content, fmt.Sprintf("%s の %s に %d 個のコミットを push した", w.FullName, target.name, len(commits)), nil
}

// claimPush は run の行を押さえ、run が clone でリポジトリ w のインストールに決まっていることを確かめてから、タスクで
// push する権利を run に取る。別の run が持っていれば toolInputError。
func (t *Tools) claimPush(ctx context.Context, r agentrun.Run, w project.WorkRepository) error {
	return t.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := t.runs.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if cur.InstallationID == 0 {
			return toolInputError{msg: "先に clone_repository でリポジトリを取ってください"}
		}
		if cur.InstallationID != w.InstallationID {
			return toolInputError{msg: "この run は別の組織のリポジトリを扱っています。" + w.FullName + " には push できません"}
		}
		err = t.runs.ClaimPush(ctx, cur.TaskID, cur.ID)
		if errors.Is(err, domain.ErrConflict) {
			return toolInputError{msg: "別の run がこのタスクで作業中です。push はその run に任せてください"}
		}
		return err
	})
}

// pushTarget は push の宛先と、run がこのリポジトリに記録したブランチを決める。checkout した PR のブランチの記録があれば
// その PR のブランチ(prTarget)。run が切ったブランチの記録があればそれ(GitHub に ref が無ければ新しいブランチとして作る)。
// 無ければタスクのキーとタイトルから名前を作り(agentBranchName)、GitHub で空いている名前(名前、名前-v2 … 名前-v20)を
// DB に記録する。プロジェクトに登録していないリポジトリ(registered が false)には、PR のブランチにだけ push する。
func (t *Tools) pushTarget(ctx context.Context, r agentrun.Run, api appgithub.API, w project.WorkRepository, registered bool) (pushTarget, agentrun.Branch, error) {
	branches, err := t.runs.Branches(ctx, r.ID)
	if err != nil {
		return pushTarget{}, agentrun.Branch{}, err
	}
	i := slices.IndexFunc(branches, func(b agentrun.Branch) bool { return b.RepositoryID == w.GitHubRepositoryID })
	if i >= 0 && branches[i].IsPullRequest() {
		target, err := t.prTarget(ctx, r, api, w, branches[i])
		return target, branches[i], err
	}
	if !registered {
		return pushTarget{}, agentrun.Branch{}, toolInputError{msg: fmt.Sprintf(
			"%s はプロジェクトに登録されていないので、紐づいた PR のブランチにだけ push できます。checkout_pull_request で PR を取ってください", w.FullName)}
	}
	if i >= 0 {
		target, err := lookupBranch(ctx, api, w, branches[i].Name)
		return target, branches[i], err
	}
	v, _, err := t.tasks.ReadAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return pushTarget{}, agentrun.Branch{}, err
	}
	name := agentBranchName(v.Key.String(), v.Task.Title.String())
	for n := 1; n <= maxBranchSuffix; n++ {
		candidate := agentrun.WithSuffix(name, n)
		target, err := lookupBranch(ctx, api, w, candidate)
		if err != nil {
			return pushTarget{}, agentrun.Branch{}, err
		}
		if target.exists {
			continue
		}
		b := agentrun.Branch{RunID: r.ID, RepositoryID: w.GitHubRepositoryID, FullName: w.FullName, Name: candidate}
		if err := t.runs.SaveBranch(ctx, b); err != nil {
			return pushTarget{}, agentrun.Branch{}, err
		}
		return target, b, nil
	}
	return pushTarget{}, agentrun.Branch{}, toolInputError{msg: fmt.Sprintf("%s から %s までのブランチ名がすべて使われています", name, agentrun.WithSuffix(name, maxBranchSuffix))}
}

// prTarget は checkout した PR のブランチの記録 b を push の宛先にする。PR がまだタスクに紐づいていること(DB。リポジトリの
// ID と番号で探す)と、GitHub で開いていて、フォークからでなく、head のブランチが記録の名前のままで、ブランチがあることを
// 確かめる。ブランチが無ければ新しく作らずに toolInputError。
func (t *Tools) prTarget(ctx context.Context, r agentrun.Run, api appgithub.API, w project.WorkRepository, b agentrun.Branch) (pushTarget, error) {
	prs, err := t.pullRequests.PullRequestsAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return pushTarget{}, err
	}
	if !slices.ContainsFunc(prs, func(v appgithub.PullRequestView) bool {
		return int64(v.PullRequest.Repository) == b.RepositoryID && v.PullRequest.Number == b.PullRequest
	}) {
		return pushTarget{}, toolInputError{msg: fmt.Sprintf("%s の PR #%d はもうこのタスクに紐づいていないので、push できません", w.FullName, b.PullRequest)}
	}
	head, err := api.PullRequestHead(ctx, w.InstallationID, w.FullName, b.PullRequest)
	if err != nil {
		return pushTarget{}, err
	}
	if err := checkPullRequestHead(head, w, b.PullRequest); err != nil {
		return pushTarget{}, err
	}
	if head.HeadRef != b.Name {
		return pushTarget{}, toolInputError{msg: fmt.Sprintf("%s の PR #%d の head のブランチが %s ではなくなったので、push できません", w.FullName, b.PullRequest, b.Name)}
	}
	target, err := lookupBranch(ctx, api, w, b.Name)
	if err != nil {
		return pushTarget{}, err
	}
	if !target.exists {
		return pushTarget{}, errPRBranchMissing(w, b)
	}
	return target, nil
}

func errPRBranchMissing(w project.WorkRepository, b agentrun.Branch) error {
	return toolInputError{msg: fmt.Sprintf("%s に PR #%d のブランチ %s がありません。新しいブランチは作りません", w.FullName, b.PullRequest, b.Name)}
}

// pushedPR は PR のブランチの記録 b で、GitHub の先頭 head のツリーが作業場所と同じときに、push 済みとして返してよいかを
// 決める。head が記録の先頭のままなら、push するものが無いだけなので記録を変えない(取り直しで残したずれた回数を 0 に
// 戻さない)。head が記録の先頭から先へ進んでいれば(GitHub で記録の先頭が head の祖先)、ref を動かした後に落ちた push の
// 再実行として、head を push した先頭として記録する。前に戻った・別の歴史になったなら false(作業場所の出力だけで記録を
// 動かさず、先頭のずれとして CheckHead に任せる)。
func (t *Tools) pushedPR(ctx context.Context, r agentrun.Run, api appgithub.API, w project.WorkRepository, b agentrun.Branch, head string) (bool, error) {
	if head == b.ExpectedHead {
		return true, nil
	}
	forward, err := api.IsAncestor(ctx, w.InstallationID, w.FullName, b.ExpectedHead, head)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil || !forward {
		return false, err
	}
	return true, t.savePushed(ctx, r, b, head)
}

// savePushed は、run r がブランチの記録 b の先頭を head に動かした(push した)ことを記録する。run の行を押さえて最後の CI
// 待ちの結果を消し(push の前のコミットのものになるので)、ブランチの記録を保存する。
func (t *Tools) savePushed(ctx context.Context, r agentrun.Run, b agentrun.Branch, head string) error {
	return t.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := t.runs.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if err := t.runs.Save(ctx, cur.Pushed()); err != nil {
			return err
		}
		return t.runs.SaveBranch(ctx, b.Pushed(head))
	})
}

// checkPRHead は PR のブランチの記録 b について、GitHub のブランチの先頭 head が記録の先頭のままかを CheckHead で確かめる。
// 変わっていれば、ずれとして数えた記録を保存してから CheckHead のエラー(取り直しを求める。2 回目ならやめる)を返す。
func (t *Tools) checkPRHead(ctx context.Context, b agentrun.Branch, head string) error {
	moved, err := b.CheckHead(head)
	if err == nil {
		return nil
	}
	if serr := t.runs.SaveBranch(ctx, moved); serr != nil {
		return serr
	}
	return err
}

// checkOwnHead は run が切ったブランチの記録 b について、GitHub のブランチの先頭 head が、前回の push で記録した先頭の
// ままか、そこから先へ進んだだけ(GitHub で記録の先頭が head の祖先)かを確かめる。前に戻された・書き換えられた(記録の
// 先頭が GitHub に無いときを含む)なら toolInputError(作業場所の HEAD は戻された先頭から続いているので、そのまま push すると
// 人が落としたコミットが早送りで戻る)。まだ先頭を記録していなければ確かめない。ずれた回数は数えない(取り直しは、この
// ブランチの PR の checkout で記録の先頭を合わせ直す)。
func checkOwnHead(ctx context.Context, api appgithub.API, w project.WorkRepository, b agentrun.Branch, head string) error {
	if b.ExpectedHead == "" || head == b.ExpectedHead {
		return nil
	}
	forward, err := api.IsAncestor(ctx, w.InstallationID, w.FullName, b.ExpectedHead, head)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		forward = false
	case err != nil:
		return err
	}
	if !forward {
		return toolInputError{msg: fmt.Sprintf("ブランチ %s の先頭が、前回の push の後に戻されたか書き換えられたので push しません(人が落としたコミットを戻さないため)。"+
			"このブランチの PR があれば checkout_pull_request で取り直してから作業をやり直し、無ければそのことを最後の応答に書いて終えてください。", b.Name)}
	}
	return nil
}

// recheckPRHead は PR のブランチの記録 b について、GitHub のブランチの今の先頭を読み直して checkPRHead で確かめる。ブランチが
// 無ければ toolInputError(新しく作らない)。
func (t *Tools) recheckPRHead(ctx context.Context, api appgithub.API, w project.WorkRepository, b agentrun.Branch) error {
	now, err := lookupBranch(ctx, api, w, b.Name)
	if err != nil {
		return err
	}
	if !now.exists {
		return errPRBranchMissing(w, b)
	}
	return t.checkPRHead(ctx, b, now.head.HeadSHA)
}

// verifiedRepo は GitHub でリポジトリ w を名前で読み、決めたときの ID のままかを確かめる。名前が別のリポジトリに移って
// いれば ErrValidation。
func verifiedRepo(ctx context.Context, api appgithub.API, w project.WorkRepository) (github.RepoInfo, error) {
	info, err := api.Repo(ctx, w.InstallationID, w.FullName)
	if err != nil {
		return github.RepoInfo{}, err
	}
	if info.ID != w.GitHubRepositoryID {
		return github.RepoInfo{}, fmt.Errorf("%w: %s は別のリポジトリに変わっています(名前が別のリポジトリに移ったおそれがあります)。"+
			"プロジェクトに登録したリポジトリか、タスクに紐づいた PR を確かめるよう頼んでください", domain.ErrValidation, w.FullName)
	}
	return info, nil
}

// lookupBranch はブランチ name を GitHub で読む。無ければ exists が false の宛先。
func lookupBranch(ctx context.Context, api appgithub.API, w project.WorkRepository, name string) (pushTarget, error) {
	head, err := api.Branch(ctx, w.InstallationID, w.FullName, name)
	if errors.Is(err, domain.ErrNotFound) {
		return pushTarget{name: name}, nil
	}
	if err != nil {
		return pushTarget{}, err
	}
	return pushTarget{name: name, exists: true, head: head}, nil
}

// pusher は 1 回の push の作業場所と GitHub の操作をまとめる。
type pusher struct {
	t      *Tools
	api    appgithub.API
	run    agentrun.Run
	repo   project.WorkRepository
	dir    string
	target pushTarget
}

// git は作業場所のリポジトリで git を動かす。引数はシェルを通さずに渡し、トークンは渡さない(fetch は fetchBranch)。
func (p *pusher) git(ctx context.Context, args ...string) (ExecResult, error) {
	return p.t.sandbox.Exec(ctx, p.run.ID, ExecCommand{
		Args:    append([]string{"git", "-C", p.dir}, args...),
		Timeout: fileTimeout,
	})
}

// gitOutput は git を動かし、0 で終わったときの stdout を返す(ほかは commandFailed)。
func (p *pusher) gitOutput(ctx context.Context, what string, args ...string) ([]byte, error) {
	res, err := p.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	if err := commandFailed(what, res); err != nil {
		return nil, err
	}
	return res.Stdout, nil
}

// gitLine は git の出力の 1 行目が SHA であることを確かめて返す。
func (p *pusher) gitLine(ctx context.Context, what string, args ...string) (string, error) {
	out, err := p.gitOutput(ctx, what, args...)
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if !isSHA(sha) {
		return "", toolInputError{msg: "作業場所の git の出力を読めませんでした(" + what + ")"}
	}
	return sha, nil
}

// fetch はブランチ branch を読み取りのトークンで refs/remotes/origin/<branch> に取る。
func (p *pusher) fetch(ctx context.Context, branch string) error {
	res, err := p.t.fetchBranch(ctx, p.run.ID, p.api, p.repo, branch)
	if err != nil {
		return err
	}
	return commandFailed("fetch", res)
}

// fetchBranch は作業場所の repoDir(w) のリポジトリに、w のブランチ branch を refs/remotes/origin/<branch> に取り、その結果を
// 返す。トークンはリポジトリ 1 つに絞った読み取りのもので、Secrets でだけ渡す。URL は w のものを直に渡す(作業場所の
// origin はエージェントが書き換えられるので使わない)。
func (t *Tools) fetchBranch(ctx context.Context, id agentrun.ID, api appgithub.API, w project.WorkRepository, branch string) (ExecResult, error) {
	token, _, err := api.ScopedToken(ctx, w.InstallationID, github.TokenScope{RepositoryIDs: []int64{w.GitHubRepositoryID}})
	if err != nil {
		return ExecResult{}, err
	}
	return t.sandbox.Exec(ctx, id, ExecCommand{
		Args: []string{
			"git", "-C", repoDir(w.FullName),
			"fetch", "--no-tags", "--", "https://github.com/" + w.FullName + ".git", "+refs/heads/" + branch + ":" + remoteRef(branch),
		},
		Secrets: gitAuthSecrets(token),
		Timeout: fetchTimeout,
	})
}

// remoteRef は作業場所のリモートの追跡ブランチ。
func remoteRef(branch string) string {
	return "refs/remotes/origin/" + branch
}

// base は作り直すコミットの起点を返す。既存のブランチなら GitHub で読んだ先頭(作業場所の HEAD の祖先でなければ
// toolInputError)。新しいブランチなら HEAD と既定のブランチの分かれた点(既定のブランチが進んでも rebase を求めない)
// で、GitHub の既定のブランチの先頭の祖先でなければ toolInputError。
func (p *pusher) base(ctx context.Context, defaultBranch string) (string, error) {
	if p.target.exists {
		if err := p.fetch(ctx, p.target.name); err != nil {
			return "", err
		}
		base := p.target.head.HeadSHA
		res, err := p.git(ctx, "merge-base", "--is-ancestor", base, "HEAD")
		if err != nil {
			return "", err
		}
		if res.ExitCode == 1 && !res.TimedOut {
			return "", toolInputError{msg: "リモートのブランチの先頭(" + base + ")から続くコミットにしてください。push_branch がリモートのブランチを " +
				remoteRef(p.target.name) + " に取ってあるので、git rebase " + remoteRef(p.target.name) +
				" してから呼び直してください(作業場所からは fetch できません)"}
		}
		if err := commandFailed("merge-base", res); err != nil {
			return "", err
		}
		return base, nil
	}
	if err := p.fetch(ctx, defaultBranch); err != nil {
		return "", err
	}
	res, err := p.git(ctx, "merge-base", "HEAD", remoteRef(defaultBranch))
	if err != nil {
		return "", err
	}
	if res.ExitCode == 1 && !res.TimedOut {
		return "", toolInputError{msg: "作業場所の HEAD と既定のブランチ " + defaultBranch + " に共通の祖先がありません"}
	}
	if err := commandFailed("merge-base", res); err != nil {
		return "", err
	}
	base := strings.TrimSpace(string(res.Stdout))
	if !isSHA(base) {
		return "", toolInputError{msg: "作業場所の git の出力を読めませんでした(merge-base)"}
	}
	// 分かれた点は作業場所の答えなので、GitHub の既定のブランチの歴史の上にあるかを確かめる(別のブランチの、確かめて
	// いない変更の上に新しいブランチを立てない)。
	head, err := p.api.Branch(ctx, p.repo.InstallationID, p.repo.FullName, defaultBranch)
	if err != nil {
		return "", err
	}
	onDefault, err := p.api.IsAncestor(ctx, p.repo.InstallationID, p.repo.FullName, base, head.HeadSHA)
	if errors.Is(err, domain.ErrNotFound) {
		return "", toolInputError{msg: "既定のブランチ " + defaultBranch + " から分かれた点のコミット " + base + " が GitHub にありません。既定のブランチから分かれたブランチでコミットしてください"}
	}
	if err != nil {
		return "", err
	}
	if !onDefault {
		return "", toolInputError{msg: "作業場所の HEAD が既定のブランチ " + defaultBranch + " から分かれていません。既定のブランチから分かれたブランチでコミットしてください"}
	}
	return base, nil
}

// commits は base..HEAD のコミットを古い順に読む。コミットが無い・マージコミットがある・base から 1 本に続いて
// いないなら toolInputError。
func (p *pusher) commits(ctx context.Context, base string) ([]sandboxCommit, error) {
	out, err := p.gitOutput(ctx, "rev-list", "rev-list", "--reverse", "--parents", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	var lines [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			// 空白だけの行。下で fields[0] を読むので先に断る(1 つだけの行は根のコミットで、下で続かないとして断る)。
			return nil, toolInputError{msg: "作業場所の git の出力を読めませんでした(rev-list)"}
		}
		for _, f := range fields {
			if !isSHA(f) {
				return nil, toolInputError{msg: "作業場所の git の出力を読めませんでした(rev-list)"}
			}
		}
		// マージの枝のコミットも base..HEAD に並ぶので、続きを確かめる前にマージコミットを探す。
		if len(fields) > 2 {
			return nil, toolInputError{msg: "マージコミット " + fields[0] + " は push できません。rebase で 1 本のコミットの列にしてください"}
		}
		lines = append(lines, fields)
	}
	if len(lines) > maxPushCommits {
		return nil, toolInputError{msg: fmt.Sprintf("1 回の push は %d コミットまでです。まとめてください", maxPushCommits)}
	}
	var commits []sandboxCommit
	parent := base
	for _, fields := range lines {
		if len(fields) < 2 || fields[1] != parent {
			return nil, toolInputError{msg: "コミット " + fields[0] + " が " + parent + " から続いていません。rebase で 1 本のコミットの列にしてください"}
		}
		c, err := p.readCommit(ctx, fields[0], parent)
		if err != nil {
			return nil, err
		}
		commits = append(commits, c)
		parent = c.sha
	}
	if len(commits) == 0 {
		return nil, toolInputError{msg: "push するコミットがありません。作業場所で git commit してから呼んでください"}
	}
	return commits, nil
}

// readCommit はコミット sha を git cat-file commit で読む。親が parent 1 つだけでなければ toolInputError。
func (p *pusher) readCommit(ctx context.Context, sha, parent string) (sandboxCommit, error) {
	out, err := p.gitOutput(ctx, "読み取り", "cat-file", "commit", sha)
	if err != nil {
		return sandboxCommit{}, err
	}
	bad := toolInputError{msg: "作業場所のコミット " + sha + " を読めませんでした"}
	header, message, ok := bytes.Cut(out, []byte("\n\n"))
	if !ok {
		header, message = out, nil
	}
	c := sandboxCommit{sha: sha, message: strings.ToValidUTF8(string(message), "�")}
	var parents []string
	for _, line := range strings.Split(string(header), "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			c.tree = value
		case "parent":
			parents = append(parents, value)
		}
	}
	if !isSHA(c.tree) {
		return sandboxCommit{}, bad
	}
	if len(parents) != 1 || parents[0] != parent {
		return sandboxCommit{}, toolInputError{msg: "コミット " + sha + " の親が " + parent + " ではありません。rebase で 1 本のコミットの列にしてください"}
	}
	c.parent = parent
	return c, nil
}

// recreate はコミットを古い順に GitHub で作り直し、最後のコミットの SHA を返す。ref は動かさない。先にすべての
// コミットの変更を読んで確かめ(.github/workflows/・サブモジュール・使えないモード・ファイルの大きさ)、どれかが
// 通らなければ GitHub に何も作らない。通ったら、コミットごとに blob を送り、親の tree に重ねたツリーの SHA が
// 作業場所のコミットのツリーと同じかを確かめてからコミットを作る。
func (p *pusher) recreate(ctx context.Context, base string, commits []sandboxCommit) (string, error) {
	changes := make([][]github.TreeEntry, len(commits))
	sizes := map[string]int{}
	for i, c := range commits {
		entries, err := p.changes(ctx, c)
		if err != nil {
			return "", err
		}
		for _, e := range entries {
			if _, ok := sizes[e.BlobSHA]; e.BlobSHA == "" || ok {
				continue
			}
			if sizes[e.BlobSHA], err = p.blobSize(ctx, e); err != nil {
				return "", err
			}
		}
		changes[i] = entries
	}

	inst, repo := p.repo.InstallationID, p.repo.FullName
	tree, err := p.api.CommitTree(ctx, inst, repo, base)
	if err != nil {
		return "", err
	}
	parent := base
	uploaded := map[string]bool{}
	for i, c := range commits {
		entries := changes[i]
		for _, e := range entries {
			if e.BlobSHA == "" || uploaded[e.BlobSHA] {
				continue
			}
			if err := p.uploadBlob(ctx, e, sizes[e.BlobSHA]); err != nil {
				return "", err
			}
			uploaded[e.BlobSHA] = true
		}
		if len(entries) > 0 {
			if tree, err = p.api.CreateTree(ctx, inst, repo, tree, entries); err != nil {
				return "", err
			}
		}
		if tree != c.tree {
			return "", toolInputError{msg: fmt.Sprintf("GitHub で作り直したコミット %s のツリーが作業場所のツリーと合いません。push をやめました(ブランチは動かしていません)", c.sha)}
		}
		parent, err = p.api.CreateCommit(ctx, inst, repo, github.NewCommit{
			Message: c.message, TreeSHA: tree, Parents: []string{parent},
		})
		if err != nil {
			return "", err
		}
	}
	return parent, nil
}

// changes はコミット c が親から変えたファイルを git diff-tree で読み、ツリーの項目にする(BlobSHA は作業場所の
// blob の SHA。消すものは空)。.github/workflows/ や AI エージェント向けの指示ファイルを変えるもの(CheckPushPaths)・
// サブモジュール・使えないモードは toolInputError か ErrValidation。
func (p *pusher) changes(ctx context.Context, c sandboxCommit) ([]github.TreeEntry, error) {
	out, err := p.gitOutput(ctx, "diff-tree", "diff-tree", "-r", "--no-renames", "-z", c.parent, c.sha)
	if err != nil {
		return nil, err
	}
	bad := toolInputError{msg: "作業場所のコミット " + c.sha + " の変更を読めませんでした"}
	parts := strings.Split(string(out), "\x00")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts)%2 != 0 {
		return nil, bad
	}
	var entries []github.TreeEntry
	var paths []string
	for i := 0; i < len(parts); i += 2 {
		fields := strings.Fields(strings.TrimPrefix(parts[i], ":"))
		path := parts[i+1]
		if !strings.HasPrefix(parts[i], ":") || len(fields) != 5 {
			return nil, bad
		}
		srcMode, dstMode, dstSHA, status := fields[0], fields[1], fields[3], fields[4]
		if srcMode == modeGitlink || dstMode == modeGitlink {
			return nil, toolInputError{msg: "サブモジュール(" + path + ")を変えるコミットは push できません"}
		}
		paths = append(paths, path)
		switch status {
		case "A", "M", "T":
			if !pushableMode(dstMode) || (status != "A" && !pushableMode(srcMode)) || !isSHA(dstSHA) {
				return nil, toolInputError{msg: "push できないファイルの種類です(" + path + " のモード " + dstMode + ")"}
			}
			entries = append(entries, github.TreeEntry{Path: path, Mode: dstMode, BlobSHA: dstSHA})
		case "D":
			if !pushableMode(srcMode) || dstMode != modeNone {
				return nil, toolInputError{msg: "push できないファイルの種類です(" + path + " のモード " + srcMode + ")"}
			}
			entries = append(entries, github.TreeEntry{Path: path, Mode: srcMode})
		default:
			return nil, bad
		}
	}
	if err := agentrun.CheckPushPaths(paths); err != nil {
		return nil, err
	}
	return entries, nil
}

// pushableMode は GitHub に blob として作れるファイルのモードか。
func pushableMode(mode string) bool {
	return mode == modeFile || mode == modeExecutable || mode == modeSymlink
}

// blobSize は項目 e の blob の大きさを作業場所で読む。上限を超えれば toolInputError(切れた中身を送らない)。
func (p *pusher) blobSize(ctx context.Context, e github.TreeEntry) (int, error) {
	out, err := p.gitOutput(ctx, "読み取り", "cat-file", "-s", e.BlobSHA)
	if err != nil {
		return 0, err
	}
	size, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, toolInputError{msg: "作業場所のファイル " + e.Path + " の大きさを読めませんでした"}
	}
	if size > maxPushBlobBytes {
		return 0, toolInputError{msg: fmt.Sprintf("ファイル %s が大きすぎます(%d バイト。push できるのは %d バイトまで)", e.Path, size, maxPushBlobBytes)}
	}
	return size, nil
}

// uploadBlob は大きさ size(blobSize で読んだもの)の項目 e の blob を作業場所から読んで GitHub に送る。全部を
// 読めなかったもの・GitHub の SHA が作業場所と違うものは toolInputError(切れた・壊れた中身を送らない)。
func (p *pusher) uploadBlob(ctx context.Context, e github.TreeEntry, size int) error {
	content, err := p.gitOutput(ctx, "読み取り", "cat-file", "blob", e.BlobSHA)
	if err != nil {
		return err
	}
	if len(content) != size {
		return toolInputError{msg: "作業場所のファイル " + e.Path + " を全部は読めませんでした"}
	}
	sha, err := p.api.CreateBlob(ctx, p.repo.InstallationID, p.repo.FullName, content)
	if err != nil {
		return err
	}
	if sha != e.BlobSHA {
		return toolInputError{msg: "GitHub に送ったファイル " + e.Path + " の SHA が作業場所と合いません。push をやめました(ブランチは動かしていません)"}
	}
	return nil
}

// syncSandbox は push したブランチを作業場所に fetch し、git reset --soft でリモートの先頭に合わせる(ツリーは同じ
// なので作業ツリーと index は変わらない)。git が失敗したら push は済んでいるので、エラーにせずにその旨の文を返す。
func (p *pusher) syncSandbox(ctx context.Context) (string, error) {
	const failed = "ただし作業場所をリモートの先頭に合わせられませんでした。続けてコミットする前に push_branch をもう一度呼んでください。"
	branch := p.target.name
	res, err := p.t.fetchBranch(ctx, p.run.ID, p.api, p.repo, branch)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 || res.TimedOut {
		return failed, nil
	}
	res, err = p.git(ctx, "reset", "--soft", remoteRef(branch))
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 || res.TimedOut {
		return failed, nil
	}
	return "作業場所の HEAD を " + remoteRef(branch) + " に合わせました。", nil
}

// isSHA は s が git の SHA-1(40 文字の小文字の 16 進数)か。作業場所の出力をコマンドの引数に戻す前に確かめる
// (- で始まる値を選択肢として読ませない)。
func isSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type createPRInput struct {
	Repository *string `json:"repository"`
	Title      *string `json:"title"`
	Body       *string `json:"body"`
}

// createPullRequest はこの run が push したブランチを head、リポジトリの既定のブランチを base にした PR を出す。
// 宛先のブランチは DB の記録(Branches)から決め、モデルの入力からは取らない。記録があっても GitHub にブランチが
// 無ければ(push が ref を作る前に失敗した)push を促す。開いている PR が既にあれば、作らずにその番号と URL を返す
// (再実行で二重にならない)。どちらの PR も run が出した PR として記録する(SavePullRequest)。
// 本文には「Closes <キー>」を足す。取り込んだ Issue と同じリポジトリの PR なら、閉じる行を「Closes <キー> (Close #n)」の
// 1 行にする(prBody)。
// タイトル・本文でほかのタスクのキーを閉じる形で書いていたら、Refs で書くよう促す
// (マージでほかのタスクを動かさない)。ブランチ名(この修正の前に記録したもの)がほかのタスクのキーを含むときも断る
// (取り込みはブランチ名のキーを必ず閉じるとして紐づけるため)。
func (t *Tools) createPullRequest(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in createPRInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil {
		return "", "", toolInputError{msg: "repository が要ります"}
	}
	if in.Title == nil || strings.TrimSpace(cleanText(*in.Title)) == "" {
		return "", "", toolInputError{msg: "title が要ります"}
	}
	title := strings.TrimSpace(cleanText(*in.Title))
	if n := utf8.RuneCountInString(title); n > maxPRTitleRunes {
		return "", "", toolInputError{msg: fmt.Sprintf("title が長すぎます(%d 文字。%d 文字まで)", n, maxPRTitleRunes)}
	}
	body := ""
	if in.Body != nil {
		body = cleanText(*in.Body)
	}
	w, err := t.registeredRepo(ctx, r, *in.Repository)
	if err != nil {
		return "", "", err
	}
	cur, err := t.runs.Find(ctx, r.ID)
	if err != nil {
		return "", "", err
	}
	if cur.InstallationID != w.InstallationID {
		return "", "", toolInputError{msg: "この run は " + w.FullName + " に push していません。先に push_branch で push してください"}
	}
	branches, err := t.runs.Branches(ctx, r.ID)
	if err != nil {
		return "", "", err
	}
	head := ""
	for _, b := range branches {
		if b.RepositoryID == w.GitHubRepositoryID {
			if b.IsPullRequest() {
				return "", "", toolInputError{msg: fmt.Sprintf("このリポジトリでは PR #%d のブランチで作業しています。新しい PR は出せません", b.PullRequest)}
			}
			head = b.Name
		}
	}
	if head == "" {
		return "", "", toolInputError{msg: "先に push_branch で push してください(" + w.FullName + " に push したブランチがありません)"}
	}
	api, err := t.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	info, err := verifiedRepo(ctx, api, w)
	if err != nil {
		return "", "", err
	}
	target, err := lookupBranch(ctx, api, w, head)
	if err != nil {
		return "", "", err
	}
	if !target.exists {
		return "", "", toolInputError{msg: "先に push_branch で push してください(" + w.FullName + " にブランチ " + head + " がありません)"}
	}
	number, url, err := api.OpenPullRequestForHead(ctx, w.InstallationID, w.FullName, head)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return "", "", err
	}
	if err == nil {
		// PR を作った後、記録の前に落ちた run の再開でもここに来る。
		if err := t.runs.SavePullRequest(ctx, r, w.GitHubRepositoryID, w.FullName, number); err != nil {
			return "", "", err
		}
		return fmt.Sprintf("%s には PR #%d が既に開いています: %s", w.FullName, number, url),
			fmt.Sprintf("%s の開いている PR #%d を確かめた", w.FullName, number), nil
	}
	v, _, err := t.tasks.ReadAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return "", "", err
	}
	key := v.Key.String()
	closes := false
	var candidates []task.Key
	for _, ref := range github.ClassifyKeys(title, "", body) {
		switch {
		case !ref.Kind.IsCloses():
		case ref.Key.String() == key:
			closes = true
		default:
			candidates = append(candidates, ref.Key)
		}
	}
	var fromHead []task.Key
	for _, ref := range github.ClassifyKeys("", head, "") {
		if ref.Kind.IsCloses() && ref.Key.String() != key {
			fromHead = append(fromHead, ref.Key)
		}
	}
	headOthers, err := t.closedOthers(ctx, r, fromHead)
	if err != nil {
		return "", "", err
	}
	if len(headOthers) > 0 {
		return "", "", toolInputError{msg: "push したブランチ " + head + " の名前が " + strings.Join(headOthers, "・") +
			" を閉じる形になっているので、このブランチからは PR を出せません。依頼者にそう伝えてください"}
	}
	others, err := t.closedOthers(ctx, r, candidates)
	if err != nil {
		return "", "", err
	}
	if len(others) > 0 {
		return "", "", toolInputError{msg: "タイトルか本文で " + strings.Join(others, "・") + " を閉じる形で書いています(マージでそのタスクも動きます)。" +
			"ほかのタスクに触れるときは「Refs " + others[0] + "」のように Refs の後に書くか、書かないでください"}
	}
	issue := 0 // この PR のリポジトリの Issue から取り込んだタスクなら、その番号
	if v.Task.HasIssue && v.Task.Issue.RepositoryID() == w.GitHubRepositoryID {
		issue = v.Task.Issue.Number()
	}
	body = prBody(body, key, closes, issue)
	number, url, err = api.CreatePullRequest(ctx, w.InstallationID, w.FullName, head, info.DefaultBranch, title, body)
	if err != nil {
		return "", "", err
	}
	if err := t.runs.SavePullRequest(ctx, r, w.GitHubRepositoryID, w.FullName, number); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("%s に PR #%d を出しました(%s を %s へ): %s", w.FullName, number, head, info.DefaultBranch, url),
		fmt.Sprintf("%s に PR #%d を出した", w.FullName, number), nil
}

// prBody は PR の本文を決める。取り込み元の Issue の番号 issue(0 は無し)があれば、閉じる行を本文に 1 つだけ
// 「Closes <key> (Close #n)」で置く(マージで Issue も閉じる)。モデルが「Closes <key>」か「Closes <key> (Close #n)」だけの行
// (大文字小文字・前後と語の間の空白は問わない)を書いていたら、最初のその行を完成形に書き換え(行末の CR は残す)、
// 2 行目以降のその行は消す。無ければ(キーが説明文に出るだけの場合を含む。closes は見ない)末尾に足す。
// Issue が無いときは、モデルが自分のタスクのキーを閉じる形で書いていなければ(closes が偽)末尾に「Closes <key>」を足し、
// 書いていれば本文を変えない。
func prBody(body, key string, closes bool, issue int) string {
	if issue == 0 {
		if closes {
			return body
		}
		return appendLine(body, "Closes "+key)
	}
	line := fmt.Sprintf("Closes %s (Close #%d)", key, issue)
	closed := strings.ToLower(fmt.Sprintf("closes %s", key))
	closedIssue := closed + strings.ToLower(fmt.Sprintf(" (close #%d)", issue))
	var out []string
	found := false
	for _, l := range strings.Split(body, "\n") {
		if got := strings.ToLower(strings.Join(strings.Fields(l), " ")); got != closed && got != closedIssue {
			out = append(out, l)
			continue
		}
		if found {
			continue
		}
		found = true
		if strings.HasSuffix(l, "\r") {
			out = append(out, line+"\r")
		} else {
			out = append(out, line)
		}
	}
	if !found {
		return appendLine(body, line)
	}
	return strings.Join(out, "\n")
}

// appendLine は本文の末尾に空行を挟んで行を足す(本文が空ならその行だけ)。
func appendLine(body, line string) string {
	return strings.TrimLeft(strings.TrimRight(body, "\n")+"\n\n"+line, "\n")
}

// agentBranchName はエージェントが新しく切るブランチの名前(キーとタイトルのスラッグ)を返す。スラッグがほかのタスクの
// キーの形(タイトル「SEC 12 fix」の sec-12 など)を含むなら、キーだけにする。ブランチ名のキーは GitHub の取り込みが
// 閉じるとして紐づけるので、そのまま使うと PR がほかのタスクを動かしてしまうため。タスクがあるかは見ず、キーの形の語
// (utf-8、http-2 など)でもキーだけにする(タスクの有無を探さずに済み、名前が短くなるだけで困らない)。
func agentBranchName(key, title string) string {
	name := agentrun.BranchName(key, title)
	for _, k := range github.ExtractKeys(name) {
		if k.String() != key {
			return agentrun.BranchName(key, "")
		}
	}
	return name
}

// closedOthers は閉じる形のキー keys(PR のタイトル・本文と、push したブランチ名のもの)のうち、ワークスペースの run の
// タスクでないタスクに当たるものを返す(GitHub の取り込みが同じ探し方で紐づけて閉じるもの)。タスクに当たらないキーの形の語(UTF-8 など)は除く。
func (t *Tools) closedOthers(ctx context.Context, r agentrun.Run, keys []task.Key) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var out []string
	err := t.tx.InTx(ctx, func(ctx context.Context) error {
		out = nil
		for _, k := range keys {
			l, ok, err := t.taskKeys.FindForPullRequest(ctx, r.WorkspaceID, k)
			if err != nil {
				return err
			}
			if ok && l.Task != r.TaskID {
				out = append(out, k.String())
			}
		}
		return nil
	})
	return out, err
}

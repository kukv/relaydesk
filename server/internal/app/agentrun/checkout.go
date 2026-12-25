package appagentrun

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

const toolCheckoutPullRequest = "checkout_pull_request"

type checkoutInput struct {
	Repository *string `json:"repository"`
	Number     *int    `json:"number"`
}

// checkoutPullRequest はタスクに紐づいた開いている PR のブランチを作業場所に取る(必要なら clone する)。モデルの入力は
// 紐づいた PR を選ぶのにだけ使い、リポジトリ・ブランチ・先頭は DB と GitHub から決める。フォークからの PR・開いていない
// PR・git のブランチ名として扱えない名前は断る。作業場所に取った先頭が GitHub の PR の先頭と同じことを確かめてから、
// GitHub の先頭を ExpectedHead として記録する(push_branch はこの先頭から変わっていないかを GitHub で確かめる。run が
// create_pull_request で出した自分の PR でも、人がブランチを戻した後に記録の先頭を合わせ直すのに使う)。
func (t *Tools) checkoutPullRequest(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in checkoutInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil || in.Number == nil {
		return "", "", toolInputError{msg: "repository と number が要ります"}
	}
	want, number := strings.TrimSpace(cleanText(*in.Repository)), *in.Number
	prs, err := t.pullRequests.PullRequestsAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return "", "", err
	}
	i := slices.IndexFunc(prs, func(v appgithub.PullRequestView) bool {
		return strings.EqualFold(prRepoName(v), want) && v.PullRequest.Number == number
	})
	if i < 0 {
		return "", "", toolInputError{msg: fmt.Sprintf("%s#%d はこのタスクに紐づいた PR ではありません。list_pull_requests にある PR を指定してください", want, number)}
	}
	w, _, err := t.targetRepo(ctx, r, prRepoName(prs[i]))
	if err != nil {
		return "", "", err
	}
	if int64(prs[i].PullRequest.Repository) != w.GitHubRepositoryID {
		return "", "", toolInputError{msg: fmt.Sprintf("%s は、このタスクに紐づいた PR #%d と別のリポジトリになっています(リポジトリの名前が別のリポジトリに移ったおそれがあります)", w.FullName, number)}
	}
	api, err := t.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	head, err := api.PullRequestHead(ctx, w.InstallationID, w.FullName, number)
	if err != nil {
		return "", "", err
	}
	if err := checkPullRequestHead(head, w, number); err != nil {
		return "", "", err
	}
	if !validBranchName(head.HeadRef) {
		return "", "", toolInputError{msg: fmt.Sprintf("%s の PR #%d のブランチ名 %q は扱えません", w.FullName, number, cleanText(head.HeadRef))}
	}
	b, err := t.checkoutRecord(ctx, r, w, number, head.HeadRef)
	if err != nil {
		return "", "", err
	}
	info, err := verifiedRepo(ctx, api, w)
	if err != nil {
		return "", "", err
	}
	dir, _, err := t.ensureClone(ctx, r, api, w, info.DefaultBranch)
	if err != nil {
		return "", "", err
	}
	res, err := t.fetchBranch(ctx, r.ID, api, w, head.HeadRef)
	if err != nil {
		return "", "", err
	}
	if err := commandFailed("fetch", res); err != nil {
		return "", "", err
	}
	res, err = t.sandbox.Exec(ctx, r.ID, ExecCommand{
		Args: []string{"git", "-C", dir, "rev-parse", "--verify", remoteRef(head.HeadRef) + "^{commit}"}, Timeout: fileTimeout,
	})
	if err != nil {
		return "", "", err
	}
	if err := commandFailed("読み取り", res); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(string(res.Stdout)) != head.HeadSHA {
		return "", "", toolInputError{msg: "PR のブランチの先頭が取っている間に変わりました。もう一度 checkout_pull_request を呼んでください"}
	}
	res, err = t.sandbox.Exec(ctx, r.ID, ExecCommand{
		Args: []string{"git", "-C", dir, "checkout", "-B", head.HeadRef, head.HeadSHA}, Timeout: fileTimeout,
	})
	if err != nil {
		return "", "", err
	}
	if err := commandFailed("checkout", res); err != nil {
		return "", "", err
	}
	if err := t.runs.SaveBranch(ctx, b.CheckedOut(head.HeadSHA)); err != nil {
		return "", "", err
	}
	next := "直したらコミットして push_branch で push し、wait_for_ci で CI を待ってください。"
	if r.Mode.IsReview() {
		next = "git diff origin/" + info.DefaultBranch + "...HEAD で変更を読み、submit_review でレビューを書いてください。"
	}
	return fmt.Sprintf("%s の PR #%d(ブランチ %s)を %s に checkout しました(先頭 %s)。%s",
			w.FullName, number, head.HeadRef, dir, head.HeadSHA, next),
		fmt.Sprintf("%s の PR #%d を checkout した", w.FullName, number), nil
}

// checkoutRecord は PR #number のブランチ name を checkout するときの、run のリポジトリ w のブランチの記録を返す。記録が
// 無ければ新しい PR のブランチの記録。run が切ったブランチ name の記録なら、それを返す(run が create_pull_request で出した
// 自分の PR。PullRequest は 0 のままで push は run が切ったブランチとして進み、checkout は記録の先頭だけを合わせ直す)。
// 同じリポジトリで別のブランチ(run が切った別の名前・別の PR のもの)を記録していれば toolInputError(1 つの run は
// リポジトリごとに 1 つのブランチを扱う)。この PR への push をやめた後なら、やめたことを伝えるエラー。
func (t *Tools) checkoutRecord(ctx context.Context, r agentrun.Run, w project.WorkRepository, number int, name string) (agentrun.Branch, error) {
	branches, err := t.runs.Branches(ctx, r.ID)
	if err != nil {
		return agentrun.Branch{}, err
	}
	i := slices.IndexFunc(branches, func(b agentrun.Branch) bool { return b.RepositoryID == w.GitHubRepositoryID })
	if i < 0 {
		return agentrun.Branch{RunID: r.ID, RepositoryID: w.GitHubRepositoryID, FullName: w.FullName, Name: name, PullRequest: number}, nil
	}
	b := branches[i]
	if !b.IsPullRequest() && b.Name == name {
		return b, nil
	}
	if b.Name != name || b.PullRequest != number {
		return agentrun.Branch{}, toolInputError{msg: fmt.Sprintf("この run は %s でブランチ %s を扱っています。1 つのリポジトリで扱えるブランチは 1 つなので、PR #%d のブランチは checkout できません",
			w.FullName, b.Name, number)}
	}
	if b.GaveUp() {
		// やめた後の CheckHead は、先頭によらずやめたことを伝えるエラーを返す。
		_, err := b.CheckHead(b.ExpectedHead)
		return agentrun.Branch{}, err
	}
	return b, nil
}

// checkPullRequestHead は GitHub で読んだ PR #number の head h が、リポジトリ w で扱える PR かを確かめる: 開いていて、
// base が w で、フォークからでないこと。違えば toolInputError。
func checkPullRequestHead(h github.PullRequestHead, w project.WorkRepository, number int) error {
	switch {
	case !h.State.IsOpen():
		return toolInputError{msg: fmt.Sprintf("%s の PR #%d は開いていません(%s)", w.FullName, number, h.State)}
	case h.BaseRepositoryID != w.GitHubRepositoryID:
		return toolInputError{msg: fmt.Sprintf("GitHub の %s#%d は、%s と別のリポジトリの PR です(リポジトリの名前が別のリポジトリに移ったおそれがあります)", w.FullName, number, w.FullName)}
	case h.FromFork():
		return toolInputError{msg: fmt.Sprintf("%s の PR #%d はフォークからの PR なので扱えません", w.FullName, number)}
	}
	return nil
}

// validBranchName は name を git のブランチ名として作業場所のコマンドの引数に渡せるかを返す。空・- で始まる(選択肢として
// 読ませない)・.. や @{ を含む・空白や制御文字や ~^:?*[\ を含む・/ で始まるか終わる・.lock で終わるものは false。
func validBranchName(name string) bool {
	if name == "" || strings.HasPrefix(name, "-") || strings.Contains(name, "..") || strings.Contains(name, "@{") ||
		strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".lock") {
		return false
	}
	return !strings.ContainsFunc(name, func(c rune) bool {
		return unicode.IsSpace(c) || unicode.IsControl(c) || strings.ContainsRune(`~^:?*[\`, c)
	})
}

package appagentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	authorName, email string
	authoredAt        time.Time
	message           string
}

// pushBranch はエージェントが作業場所で作ったコミットを、worker が確かめてから GitHub の Git Data API で作り直し、
// ブランチを動かす。作業場所では git push をしない(書き込みのトークンは API の呼び出しの中でだけ取られ、この道具にも
// 作業場所にも現れない)。作業場所の出力は信じない: 宛先は DB とタスクから決め、ブランチの先頭と保護は GitHub から
// 読み、GitHub で作ったツリーが作業場所のコミットのツリーと同じかを確かめてから、最後に 1 回だけ ref を動かす。
func (t *Tools) pushBranch(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in pushInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil {
		return "", "", toolInputError{msg: "repository が要ります"}
	}
	w, err := t.registeredRepo(ctx, r, *in.Repository)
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
	info, err := api.Repo(ctx, w.InstallationID, w.FullName)
	if err != nil {
		return "", "", err
	}
	if info.ID != w.GitHubRepositoryID {
		return "", "", fmt.Errorf("%w: %s は登録した後に別のリポジトリに変わっています。プロジェクトの設定を確かめるよう頼んでください",
			domain.ErrValidation, w.FullName)
	}
	target, err := t.pushTarget(ctx, r, api, w)
	if err != nil {
		return "", "", err
	}
	if err := agentrun.CheckPushTarget(target.name, info.DefaultBranch, target.head.Protected); err != nil {
		return "", "", err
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
		if remoteTree == localTree {
			note, err := p.syncSandbox(ctx)
			if err != nil {
				return "", "", err
			}
			return fmt.Sprintf("%s のブランチ %s は push 済みです(GitHub の先頭は %s)。%s", w.FullName, target.name, target.head.HeadSHA, note),
				w.FullName + " の " + target.name + " が push 済みであることを確かめた", nil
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
	if target.exists {
		err = api.UpdateRef(ctx, w.InstallationID, w.FullName, target.name, head)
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

// pushTarget は push の宛先を決める。run がこのリポジトリに push したブランチ(DB)があればそれ(GitHub に ref が
// 無ければ新しいブランチとして作る)。無ければタスクのキーとタイトルから名前を作り(agentBranchName)、GitHub で
// 空いている名前(名前、名前-v2 … 名前-v20)を DB に記録する。
func (t *Tools) pushTarget(ctx context.Context, r agentrun.Run, api appgithub.API, w project.WorkRepository) (pushTarget, error) {
	branches, err := t.runs.Branches(ctx, r.ID)
	if err != nil {
		return pushTarget{}, err
	}
	for _, b := range branches {
		if b.RepositoryID == w.GitHubRepositoryID {
			return lookupBranch(ctx, api, w, b.Name)
		}
	}
	v, _, err := t.tasks.ReadAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return pushTarget{}, err
	}
	name := agentBranchName(v.Key.String(), v.Task.Title.String())
	for n := 1; n <= maxBranchSuffix; n++ {
		candidate := agentrun.WithSuffix(name, n)
		target, err := lookupBranch(ctx, api, w, candidate)
		if err != nil {
			return pushTarget{}, err
		}
		if target.exists {
			continue
		}
		b := agentrun.Branch{RunID: r.ID, RepositoryID: w.GitHubRepositoryID, FullName: w.FullName, Name: candidate}
		if err := t.runs.SaveBranch(ctx, b); err != nil {
			return pushTarget{}, err
		}
		return target, nil
	}
	return pushTarget{}, toolInputError{msg: fmt.Sprintf("%s から %s までのブランチ名がすべて使われています", name, agentrun.WithSuffix(name, maxBranchSuffix))}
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

// git は作業場所のリポジトリで git を動かす。引数はシェルを通さずに渡す。
func (p *pusher) git(ctx context.Context, secrets map[string]string, timeout time.Duration, args ...string) (ExecResult, error) {
	return p.t.sandbox.Exec(ctx, p.run.ID, ExecCommand{
		Args:    append([]string{"git", "-C", p.dir}, args...),
		Secrets: secrets,
		Timeout: timeout,
	})
}

// gitOutput は git を動かし、0 で終わったときの stdout を返す(ほかは commandFailed)。
func (p *pusher) gitOutput(ctx context.Context, what string, args ...string) ([]byte, error) {
	res, err := p.git(ctx, nil, fileTimeout, args...)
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
	res, err := p.fetchResult(ctx, branch)
	if err != nil {
		return err
	}
	return commandFailed("fetch", res)
}

// fetchResult は fetch を動かした結果を返す。トークンはリポジトリ 1 つに絞った読み取りのもので、Secrets でだけ渡す。
// URL は登録したリポジトリのものを直に渡す(作業場所の origin はエージェントが書き換えられるので使わない)。
func (p *pusher) fetchResult(ctx context.Context, branch string) (ExecResult, error) {
	token, _, err := p.api.ScopedToken(ctx, p.repo.InstallationID, github.TokenScope{RepositoryIDs: []int64{p.repo.GitHubRepositoryID}})
	if err != nil {
		return ExecResult{}, err
	}
	return p.git(ctx, gitAuthSecrets(token), fetchTimeout,
		"fetch", "--no-tags", "--", "https://github.com/"+p.repo.FullName+".git", "+refs/heads/"+branch+":"+remoteRef(branch))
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
		res, err := p.git(ctx, nil, fileTimeout, "merge-base", "--is-ancestor", base, "HEAD")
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
	res, err := p.git(ctx, nil, fileTimeout, "merge-base", "HEAD", remoteRef(defaultBranch))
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
	author := false
	for _, line := range strings.Split(string(header), "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			c.tree = value
		case "parent":
			parents = append(parents, value)
		case "author":
			if c.authorName, c.email, c.authoredAt, author = parseIdent(value); !author {
				return sandboxCommit{}, bad
			}
		}
	}
	if !isSHA(c.tree) || !author {
		return sandboxCommit{}, bad
	}
	if len(parents) != 1 || parents[0] != parent {
		return sandboxCommit{}, toolInputError{msg: "コミット " + sha + " の親が " + parent + " ではありません。rebase で 1 本のコミットの列にしてください"}
	}
	c.parent = parent
	return c, nil
}

// parseIdent は git のコミットの author の値("Name <email> 1700000000 +0900")を読む。
func parseIdent(v string) (name, email string, at time.Time, ok bool) {
	lt := strings.LastIndex(v, "<")
	gt := strings.LastIndex(v, ">")
	if lt < 0 || gt < lt {
		return "", "", time.Time{}, false
	}
	name = strings.TrimSpace(v[:lt])
	email = v[lt+1 : gt]
	fields := strings.Fields(v[gt+1:])
	if len(fields) != 2 {
		return "", "", time.Time{}, false
	}
	sec, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return "", "", time.Time{}, false
	}
	tz := fields[1]
	at = time.Unix(sec, 0).UTC()
	if len(tz) == 5 && (tz[0] == '+' || tz[0] == '-') {
		if hh, err1 := strconv.Atoi(tz[1:3]); err1 == nil {
			if mm, err2 := strconv.Atoi(tz[3:]); err2 == nil {
				offset := hh*3600 + mm*60
				if tz[0] == '-' {
					offset = -offset
				}
				at = at.In(time.FixedZone(tz, offset))
			}
		}
	}
	return strings.ToValidUTF8(name, "�"), strings.ToValidUTF8(email, "�"), at, true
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
			AuthorName: c.authorName, AuthorEmail: c.email, AuthoredAt: c.authoredAt,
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
	res, err := p.fetchResult(ctx, branch)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 || res.TimedOut {
		return failed, nil
	}
	res, err = p.git(ctx, nil, fileTimeout, "reset", "--soft", remoteRef(branch))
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
// (再実行で二重にならない)。タイトル・本文でほかのタスクのキーを閉じる形で書いていたら、Refs で書くよう促す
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
	info, err := api.Repo(ctx, w.InstallationID, w.FullName)
	if err != nil {
		return "", "", err
	}
	if info.ID != w.GitHubRepositoryID {
		return "", "", fmt.Errorf("%w: %s は登録した後に別のリポジトリに変わっています。プロジェクトの設定を確かめるよう頼んでください",
			domain.ErrValidation, w.FullName)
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
	if !closes {
		body = strings.TrimRight(body, "\n") + "\n\nCloses " + key
		body = strings.TrimLeft(body, "\n")
	}
	number, url, err = api.CreatePullRequest(ctx, w.InstallationID, w.FullName, head, info.DefaultBranch, title, body)
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("%s に PR #%d を出しました(%s を %s へ): %s", w.FullName, number, head, info.DefaultBranch, url),
		fmt.Sprintf("%s に PR #%d を出した", w.FullName, number), nil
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

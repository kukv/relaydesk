package appagentrun

import (
	"context"
	"encoding/base64"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

const (
	// fetchedDir は取得用のコンテナが GitHub から取ったリポジトリの写しを置く場所。エージェントのコンテナからは読むだけ。
	fetchedDir = "/fetched"
	// fetchLockDir は取得のロックを置く場所。取得用のコンテナにだけある(flock は読み取り専用で開いたファイルでも取れるので、
	// エージェントのコンテナから見える場所に置くと、取得を止められる)。
	fetchLockDir = "/fetch-lock"
)

// mirrorScript は写し $3(bare リポジトリ)を、GitHub のリポジトリ $4 のブランチとタグに合わせる。取得用のコンテナで動かす。
// $1 はロックのファイル。$2 が空でなく、そのブランチがあれば、写しの HEAD(clone で checkout するブランチ)をそれに合わせる。
//   - 環境変数のトークンを、git の設定・フック・コアダンプ・後に残る gc から読ませない。写しにはエージェントが書けないが、
//     イメージの設定にも頼らないよう、HOME とシステムの設定は読まず、フックを止める。
//   - 前の取得が(道具が取り消された後も)残っていれば、flock で終わるのを待つ。待つ時間もコマンドの時間の上限に入る。
//   - 取り終えるまで $1.busy を置く。途中で止まった・失敗した写しは、次の回に捨てて取り直す。
const mirrorScript = `set -eu
ulimit -c 0
export HOME=/nonexistent GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0
lock=$1 branch=$2 mirror=$3 url=$4
mkdir -p -- "${lock%/*}" "${mirror%/*}"
exec 9>"$lock"
flock 9
if [ -e "$mirror.busy" ]; then rm -rf -- "$mirror"; fi
: >"$mirror.busy"
set -- -c core.hooksPath=/dev/null -c core.fsmonitor=false -c init.templateDir= -c gc.auto=0 -c maintenance.auto=false
if [ -d "$mirror" ]; then
	git "$@" -C "$mirror" fetch --prune --no-tags --no-recurse-submodules -- "$url" '+refs/heads/*:refs/heads/*' '+refs/tags/*:refs/tags/*'
else
	git "$@" clone --bare -- "$url" "$mirror"
fi
if [ -n "$branch" ] && git -C "$mirror" show-ref --verify --quiet "refs/heads/$branch"; then
	git -C "$mirror" symbolic-ref HEAD "refs/heads/$branch"
fi
rm -f -- "$mirror.busy"
`

// mirrorDir はリポジトリ fullName(owner/name)の写しの場所。
func mirrorDir(fullName string) string {
	return fetchedDir + "/" + fullName + ".git"
}

// repoURL はリポジトリ fullName の GitHub の URL。
func repoURL(fullName string) string {
	return "https://github.com/" + fullName + ".git"
}

// updateMirror は取得用のコンテナで、リポジトリ w の写しを GitHub の今のブランチとタグに合わせ、その結果を返す。defaultBranch が
// 空でなければ、写しの HEAD もそれに合わせる(写しから clone するときに渡す)。トークンは w だけに絞った読み取りのもので、
// 取得用のコンテナの外には出ない。
func (t *Tools) updateMirror(
	ctx context.Context, id agentrun.ID, api appgithub.API, w project.WorkRepository, defaultBranch string, timeout time.Duration,
) (ExecResult, error) {
	token, _, err := api.ScopedToken(ctx, w.InstallationID, github.TokenScope{RepositoryIDs: []int64{w.GitHubRepositoryID}})
	if err != nil {
		return ExecResult{}, err
	}
	return t.sandbox.Fetch(ctx, id, FetchCommand{
		Args: []string{
			"sh", "-c", mirrorScript, "sh",
			fetchLockDir + "/" + w.FullName + ".lock", defaultBranch, mirrorDir(w.FullName), repoURL(w.FullName),
		},
		Secrets: gitAuthSecrets(token),
		Timeout: timeout,
	})
}

// gitAuthSecrets は読み取りのトークン token で github.com へ git の HTTP 認証をする環境変数を返す。FetchCommand.Secrets
// で渡すので、コマンドの引数・写しの設定に残らない。
func gitAuthSecrets(token string) map[string]string {
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	return map[string]string{
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0": "Authorization: Basic " + basic,
	}
}

// cloneFromMirror はエージェントのコンテナで、トークン無しで写しから dir に clone する。origin は GitHub の URL になる。
// 写しは別のボリュームにあり、git の転送で写すので、写しへの参照(alternates・ハードリンク)は残らない。LFS のファイルは
// 写しに無いので、git-lfs のあるイメージでもポインタのままにする(取りに行って clone が失敗しないように)。
func (t *Tools) cloneFromMirror(ctx context.Context, id agentrun.ID, w project.WorkRepository, dir string) (ExecResult, error) {
	url := repoURL(w.FullName)
	return t.sandbox.Exec(ctx, id, ExecCommand{
		Args: []string{
			"env", "GIT_LFS_SKIP_SMUDGE=1",
			"git", "-c", "url." + mirrorDir(w.FullName) + ".insteadOf=" + url, "clone", "--", url, dir,
		},
		Timeout: cloneTimeout,
	})
}

// fetchBranch は作業場所の repoDir(w) のリポジトリに、GitHub の w のブランチ branch を refs/remotes/origin/<branch> に取り、
// その結果を返す。写しを GitHub に合わせてから、エージェントのコンテナでトークン無しで写しから取る。写しの場所を直に渡す
// (作業場所の origin はエージェントが書き換えられるので使わない)。
func (t *Tools) fetchBranch(ctx context.Context, id agentrun.ID, api appgithub.API, w project.WorkRepository, branch string) (ExecResult, error) {
	res, err := t.updateMirror(ctx, id, api, w, "", fetchTimeout)
	if err != nil || res.ExitCode != 0 || res.TimedOut {
		return res, err
	}
	return t.sandbox.Exec(ctx, id, ExecCommand{
		Args: []string{
			"git", "-C", repoDir(w.FullName),
			"fetch", "--no-tags", "--", mirrorDir(w.FullName), "+refs/heads/" + branch + ":" + remoteRef(branch),
		},
		Timeout: fetchTimeout,
	})
}

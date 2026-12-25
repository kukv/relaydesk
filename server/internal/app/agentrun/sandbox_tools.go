package appagentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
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
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// GitHubAPIs はワークスペースの App の GitHub の API と、レビューを読んでよい App と、レビュー用の App の API を返す
// (appgithub.Service が満たす)。
type GitHubAPIs interface {
	APIForWorkspace(ctx context.Context, ws workspace.ID) (appgithub.API, error)
	ReviewAppsForWorkspace(ctx context.Context, ws workspace.ID) ([]github.ReviewApp, error)
	// ReviewerForRepository はリポジトリ repo にレビューを書くレビュー用の App の API と、そのリポジトリが見える
	// インストールを返す。実装用かレビュー用の App が無ければ domain.ErrNotFound、リポジトリに入っていないか、2 つの App の
	// 持ち主が違えば appgithub.ErrReviewerNotInstalled。
	ReviewerForRepository(ctx context.Context, ws workspace.ID, repo int64) (appgithub.API, int64, error)
	// AppBots は実装用とレビュー用の App の Bot の user.id を、実装用のインストール installation で引く。レビュー用が
	// 無ければ reviewer は 0。
	AppBots(ctx context.Context, ws workspace.ID, installation int64) (implementer, reviewer int64, err error)
	// ReviewerBot はレビュー用の App の Bot の user.id だけを引く。レビュー用が無ければ、GitHub を呼ばずに 0。
	ReviewerBot(ctx context.Context, ws workspace.ID, installation int64) (int64, error)
}

// WorkRepoLister はプロジェクトの作業するリポジトリを返す(appproject.WorkRepoService が満たす)。
type WorkRepoLister interface {
	WorkRepositoriesFor(ctx context.Context, ws workspace.ID, p project.ID) ([]project.WorkRepository, error)
	// Relink は登録 w を今の App のインストールにつなぎ直して返す(今のものなら GitHub を呼ばずに w のまま)。登録が消えて
	// いれば domain.ErrNotFound、App から見えなければ domain.ErrValidation。トランザクションの外で呼ぶ。
	Relink(ctx context.Context, ws workspace.ID, w project.WorkRepository) (project.WorkRepository, error)
	// RepositoryUsableBy は、依頼者 actor が GitHub のリポジトリ repo を、登録の無いまま(タスクに紐づいた PR のリポジトリとして)
	// 扱ってよいかを返す。ワークスペースのどこかのプロジェクトが repo を登録していて、actor がそのどれも見られないときだけ false。
	// 誰も登録していなければ true。
	RepositoryUsableBy(ctx context.Context, actor user.ID, ws workspace.ID, repo int64) (bool, error)
}

const (
	toolListRepositories = "list_repositories"
	toolCloneRepository  = "clone_repository"
	toolRunCommand       = "run_command"
	toolReadFile         = "read_file"
	toolWriteFile        = "write_file"
	toolReplaceInFile    = "replace_in_file"
	toolListFiles        = "list_files"

	// workspaceDir は作業場所の中で道具が扱える場所(Pod の作業ディレクトリ)。
	workspaceDir = "/workspace"
	// maxToolOutput はコマンドの stdout・stderr と、ファイルの中身をモデルに返す上限(文字数)。
	maxToolOutput = 30_000
	// maxEditFileBytes は replace_in_file で読み書きできるファイルの大きさの上限。
	maxEditFileBytes = 512 << 10
	// commandTimeout・maxCommandTimeout は run_command の既定の時間と上限。
	commandTimeout    = 10 * time.Minute
	maxCommandTimeout = 30 * time.Minute
	// cloneTimeout は clone の時間(GitHub から写しへと、写しから作業場所への、それぞれ)。fileTimeout はファイルの読み書きと一覧の時間。
	cloneTimeout = 10 * time.Minute
	fileTimeout  = time.Minute
	// readFileLimit は read_file が既定で返す行数。
	readFileLimit = 2000
	// listFilesDepth・maxListFilesDepth は list_files の既定の深さと上限。
	listFilesDepth    = 2
	maxListFilesDepth = 10
	// maxCommandInSummary はタイムラインの要約に入れるコマンドの長さ(文字数)。
	maxCommandInSummary = 60
)

// sandboxTools は作業場所の道具の名前(Specs の順)。list_repositories と紐づいた PR を読む道具は作業場所を立てない。
var sandboxTools = []string{
	toolListRepositories, toolCloneRepository, toolRunCommand, toolReadFile, toolWriteFile, toolReplaceInFile, toolListFiles,
	toolPushBranch, toolCreatePullRequest, toolListPullRequests, toolReadPullRequest, toolReadJobLog, toolCheckoutPullRequest,
	toolWaitForCI, toolSubmitReview,
}

// externalTools は時間のかかる道具(トランザクションの外で動かす)。GitHub の API を呼ぶ道具もここに入れる
// (list_pull_requests は DB だけを読むので入れない)。
var externalTools = []string{
	toolCloneRepository, toolRunCommand, toolReadFile, toolWriteFile, toolReplaceInFile, toolListFiles, toolPushBranch,
	toolCreatePullRequest, toolReadPullRequest, toolReadJobLog, toolCheckoutPullRequest, toolWaitForCI, toolSubmitReview,
}

// sandboxSpecs は作業場所の道具の定義。書く道具(ファイルの書き換え・push・PR の作成・CI 待ち)は EditOnly で、Explore の
// run には渡さない。紐づいた PR を読む道具は読むだけなので Explore の run にも渡す。submit_review はレビューの run にだけ
// 渡す(ToolsFor)。
func sandboxSpecs() []ToolSpec {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	integer := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	object := func(props map[string]any, required ...string) map[string]any {
		s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	pathDesc := "パス(" + workspaceDir + " の下。相対パスは " + workspaceDir + " から)"
	return []ToolSpec{
		{
			Name:        toolListRepositories,
			Description: "このプロジェクトで作業できるリポジトリ(owner/name)と説明を返す。直すリポジトリはここから選ぶ。",
			InputSchema: object(map[string]any{}),
		},
		{
			Name:        toolCloneRepository,
			Description: "リポジトリを作業場所の " + workspaceDir + "/<owner>/<name> に clone する。list_repositories にあるリポジトリか、list_pull_requests にある PR のリポジトリだけ。最初の clone で作業場所を立てる。clone 済みなら何もしない。",
			InputSchema: object(map[string]any{"repository": str("リポジトリ(owner/name)")}, "repository"),
		},
		{
			Name:        toolRunCommand,
			Description: "作業場所でシェルのコマンドを sh -c で動かし、終了コードと stdout・stderr の末尾を返す。既定の時間は 10 分、上限は 30 分。GitHub のトークンは渡らない(push は push_branch で)。",
			InputSchema: object(map[string]any{
				"command":        str("動かすコマンド"),
				"workdir":        str("動かす場所(" + workspaceDir + " の下。既定は " + workspaceDir + ")"),
				"timeoutSeconds": integer("時間の上限(秒。既定 600、最大 1800)"),
			}, "command"),
		},
		{
			Name:        toolReadFile,
			Description: "作業場所のファイルを行の範囲で読む。",
			InputSchema: object(map[string]any{
				"path":   str(pathDesc),
				"offset": integer("読み始める行(1 から。既定 1)"),
				"limit":  integer("読む行数(既定 2000)"),
			}, "path"),
		},
		{
			Name:        toolWriteFile,
			Description: "作業場所のファイルに content を書く(今の中身を置き換える。無いディレクトリは作る)。",
			InputSchema: object(map[string]any{"path": str(pathDesc), "content": str("ファイルの中身")}, "path", "content"),
			EditOnly:    true,
		},
		{
			Name:        toolReplaceInFile,
			Description: "作業場所のファイルの中の old を new に置き換える。old がちょうど 1 回現れるときだけ置き換える。",
			InputSchema: object(map[string]any{
				"path": str(pathDesc),
				"old":  str("置き換える文字列(ファイルの中でちょうど 1 回現れるもの)"),
				"new":  str("新しい文字列"),
			}, "path", "old", "new"),
			EditOnly: true,
		},
		{
			Name:        toolListFiles,
			Description: "作業場所のディレクトリの下のファイルとディレクトリを返す(.git の中は除く)。",
			InputSchema: object(map[string]any{
				"path":  str(pathDesc),
				"depth": integer("たどる深さ(既定 2、最大 10)"),
			}, "path"),
		},
		{
			Name: toolPushBranch,
			Description: "作業場所のリポジトリでコミットしたものを、GitHub のこのタスクのブランチ(タスクのキーから決まる)に push する。" +
				"作業場所では git push できないので、これを使う。既定のブランチから分かれたマージコミットの無いコミットの列だけを push でき、" +
				".github/workflows/ や AI エージェント向けの指示ファイル(CLAUDE.md・CLAUDE.local.md・AGENTS.md・.mcp.json・.claude/・.agents/)を変えるコミット・" +
				".env・.env.*(.env.example などのひな形を除く)を変えるコミット・サブモジュール・1 MiB を超えるファイルは push できない。" +
				"コミットは GitHub で作り直すので SHA は変わり、push の後は作業場所の HEAD をリモートの先頭に合わせる。" +
				"checkout_pull_request で取った PR は、その PR のブランチに push する(新しいブランチは切らない)。",
			InputSchema: object(map[string]any{"repository": str("リポジトリ(owner/name)")}, "repository"),
			EditOnly:    true,
		},
		{
			Name: toolCreatePullRequest,
			Description: "push_branch で push したブランチから、リポジトリの既定のブランチへの PR を出す。ブランチはこの run が push したものになる。" +
				"開いている PR が既にあれば、新しく作らずにその番号と URL を返す。本文にこのタスクのキーを閉じる形で書いていなければ、" +
				"末尾に「Closes <キー>」を足す。GitHub の Issue から取り込んだタスクで、その Issue と同じリポジトリへの PR なら、" +
				"「Closes <キー>」だけの行(と完成形の行)を 1 行の「Closes <キー> (Close #n)」にし、無ければ末尾に足す。",
			InputSchema: object(map[string]any{
				"repository": str("リポジトリ(owner/name)"),
				"title":      str("PR のタイトル(256 文字まで)"),
				"body":       str("PR の本文"),
			}, "repository", "title"),
			EditOnly: true,
		},
		{
			Name:        toolListPullRequests,
			Description: "このタスクに紐づいた PR(Renovate の PR など、人が紐づけたものを含む)を返す。リポジトリ・番号・状態・head のブランチと SHA・CI の結果・レビューの結果・紐づけの種類(閉じる/参照)。",
			InputSchema: object(map[string]any{}),
		},
		{
			Name: toolReadPullRequest,
			Description: "紐づいた PR を GitHub から読む。head のブランチ・フォークか・head の SHA の check run(GitHub Actions のジョブは jobId つき)・" +
				"commit status(statuses)・レビュー・行ごとのレビューコメントを返す。CI が失敗したら、失敗した check run の jobId を read_job_log に渡す。" +
				"レビューと行ごとのコメントは、リポジトリに書き込める人と、ワークスペースで許可した App・レビュー用の App のものだけを返す。" +
				"withheldReviews・withheldReviewComments は、それ以外の投稿者なので渡さなかった件数。許可する App は管理者が設定の「GitHub 連携」で変えられる。",
			InputSchema: object(map[string]any{
				"repository": str("リポジトリ(owner/name。list_pull_requests の repository)"),
				"number":     integer("PR の番号"),
			}, "repository", "number"),
		},
		{
			Name:        toolReadJobLog,
			Description: "GitHub Actions のジョブのログの末尾を読む。jobId は read_pull_request の checks にあるもの。",
			InputSchema: object(map[string]any{
				"repository": str("リポジトリ(owner/name)"),
				"jobId":      integer("ジョブの ID(read_pull_request の checks の jobId)"),
			}, "repository", "jobId"),
		},
		{
			Name:        toolCheckoutPullRequest,
			Description: "タスクに紐づいた開いている PR のブランチを作業場所に取る(必要なら clone する)。フォークからの PR は扱えない。直したらコミットして push_branch で push する。",
			InputSchema: object(map[string]any{
				"repository": str("リポジトリ(owner/name。list_pull_requests の repository)"),
				"number":     integer("PR の番号"),
			}, "repository", "number"),
		},
		{
			Name:        toolWaitForCI,
			Description: "push したブランチ(か checkout_pull_request で取った PR のブランチ)の、開いている PR の CI の結果を待つ。待つ間は run が止まり、結果が出たら(長くて 30 分)この道具の結果として返る。5 分たっても CI が 1 つも無ければ、そのことを返す。",
			InputSchema: object(map[string]any{"repository": str("リポジトリ(owner/name)")}, "repository"),
			EditOnly:    true,
		},
		{
			Name: toolSubmitReview,
			Description: "checkout_pull_request で取って読んだ PR に、レビューを 1 件書く。PR ごとに 1 回だけ呼び、指摘が無くても findings を [] にして呼ぶ。" +
				"差分の中の行への指摘はその行に、外の行への指摘はレビューの本文に出る。summary に指摘の件数は書かない。" +
				"checkout の後に PR の先頭が変わっていたら書かずに断るので、取り直して読み直す。",
			InputSchema: object(map[string]any{
				"repository": str("リポジトリ(owner/name。list_pull_requests の repository)"),
				"number":     integer("PR の番号"),
				"summary":    str(fmt.Sprintf("レビューの結論(直すべき点があるか)と、ファイルの行に結びつかない確かめられなかったことだけ(1〜%d 文字)。それが無ければ結論だけ。PR の内容(何を変えたか)の説明と、指摘に書いたことは書かない", maxReviewSummaryRunes)),
				"findings": map[string]any{
					"type":        "array",
					"description": "指摘(30 件まで)。無ければ []",
					"items": object(map[string]any{
						"path": str("ファイルのパス(リポジトリの中の相対パス)"),
						"line": integer("変更後のファイルの行番号(1 から)。git diff の出力の中の位置ではありません。書く前に read_file か cat -n <ファイル> で確かめる"),
						"severity": map[string]any{
							"type": "string", "enum": []string{string(agentrun.SeverityMust), string(agentrun.SeverityOptional)},
							"description": "must は直すべき(マージすると実際に困るもの)、optional は任意",
						},
						"body": str("指摘の文(1〜1500 文字)"),
					}, "path", "line", "severity", "body"),
				},
			}, "repository", "number", "summary", "findings"),
		},
	}
}

// runSandboxTool は作業場所の道具を動かし、結果の文と要約を返す。handled は name が作業場所の道具だったか。
func (t *Tools) runSandboxTool(ctx context.Context, r agentrun.Run, call ToolCall) (content, summary string, handled bool, err error) {
	if t.sandbox == nil || !slices.Contains(sandboxTools, call.Name) {
		return "", "", false, nil
	}
	switch call.Name {
	case toolListRepositories:
		content, summary, err = t.listRepositories(ctx, r, call.Input)
	case toolCloneRepository:
		content, summary, err = t.cloneRepository(ctx, r, call.Input)
	case toolRunCommand:
		content, summary, err = t.runCommand(ctx, r, call.Input)
	case toolReadFile:
		content, summary, err = t.readFile(ctx, r, call.Input)
	case toolWriteFile:
		content, summary, err = t.writeFile(ctx, r, call.Input)
	case toolReplaceInFile:
		content, summary, err = t.replaceInFile(ctx, r, call.Input)
	case toolListFiles:
		content, summary, err = t.listFiles(ctx, r, call.Input)
	case toolPushBranch:
		content, summary, err = t.pushBranch(ctx, r, call.Input)
	case toolCreatePullRequest:
		content, summary, err = t.createPullRequest(ctx, r, call.Input)
	case toolListPullRequests:
		content, summary, err = t.listPullRequests(ctx, r, call.Input)
	case toolReadPullRequest:
		content, summary, err = t.readPullRequest(ctx, r, call.Input)
	case toolReadJobLog:
		content, summary, err = t.readJobLog(ctx, r, call.Input)
	case toolCheckoutPullRequest:
		content, summary, err = t.checkoutPullRequest(ctx, r, call.Input)
	case toolWaitForCI:
		// 待つと決めたら *CIWaitRequest をエラーで返す(結果の文は CI の結果が出たときに Executor が作る)。
		err = t.waitForCI(ctx, r, call.Input)
	case toolSubmitReview:
		content, summary, err = t.submitReview(ctx, r, call.Input)
	}
	return content, summary, true, err
}

type repositoryView struct {
	FullName    string `json:"fullName"`
	Description string `json:"description"`
}

func (t *Tools) listRepositories(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	if err := decodeInput(input, &struct{}{}); err != nil {
		return "", "", err
	}
	repos, err := t.workRepos.WorkRepositoriesFor(ctx, r.WorkspaceID, r.ProjectID)
	if err != nil {
		return "", "", err
	}
	out := make([]repositoryView, 0, len(repos))
	for _, w := range repos {
		out = append(out, repositoryView{FullName: w.FullName, Description: w.Description})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return "", "", fmt.Errorf("encode list_repositories output: %w", err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), "リポジトリの一覧を読んだ", nil
}

type cloneInput struct {
	Repository *string `json:"repository"`
}

// cloneRepository は登録したリポジトリか、タスクに紐づいた PR のリポジトリ(targetRepo)を repoDir(/workspace/<owner>/<name>)
// に clone する(ensureClone)。
func (t *Tools) cloneRepository(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in cloneInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil {
		return "", "", toolInputError{msg: "repository が要ります"}
	}
	w, _, err := t.targetRepo(ctx, r, *in.Repository)
	if err != nil {
		return "", "", err
	}
	api, err := t.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	info, err := verifiedRepo(ctx, api, w)
	if err != nil {
		return "", "", err
	}
	dir, cloned, err := t.ensureClone(ctx, r, api, w, info.DefaultBranch)
	if err != nil {
		return "", "", err
	}
	if !cloned {
		return w.FullName + " は " + dir + " に clone 済みです。", w.FullName + " が clone 済みであることを確かめた", nil
	}
	return fmt.Sprintf("%s を %s に clone しました。既定のブランチは %s です。", w.FullName, dir, info.DefaultBranch), w.FullName + " を clone した", nil
}

// ensureClone は run のインストールを w のものに決め(違えば ErrValidation)、作業場所を立て(呼ぶたび。消えた後に立て直す
// ため)、w を repoDir に clone して、その場所を返す。.git があれば clone しない(cloned が false)。w は、呼び出し元が
// GitHub で ID を確かめたもの(verifiedRepo)で、defaultBranch はそのときの既定のブランチ。GitHub から取るのは取得用のコンテナで、作業場所にはその写しから clone する。
func (t *Tools) ensureClone(ctx context.Context, r agentrun.Run, api appgithub.API, w project.WorkRepository, defaultBranch string) (dir string, cloned bool, err error) {
	if err := t.bindInstallation(ctx, r.ID, w.InstallationID); err != nil {
		return "", false, err
	}
	image := w.SandboxImage
	if image == "" {
		image = t.defaultImage
	}
	if err := t.sandbox.Ensure(ctx, r.ID, image); err != nil {
		return "", false, err
	}
	dir = repoDir(w.FullName)
	if checked, err := sandboxPath(dir); err != nil || checked != dir || strings.Count(w.FullName, "/") != 1 {
		return "", false, toolInputError{msg: "リポジトリの名前から clone する場所を決められません"}
	}
	exists, err := t.sandbox.Exec(ctx, r.ID, ExecCommand{Args: []string{"test", "-d", dir + "/.git"}, Timeout: fileTimeout})
	if err != nil {
		return "", false, err
	}
	if exists.ExitCode == 0 && !exists.TimedOut {
		return dir, false, nil
	}
	res, err := t.updateMirror(ctx, r.ID, api, w, defaultBranch, cloneTimeout)
	if err != nil {
		return "", false, err
	}
	if err := commandFailed("clone", res); err != nil {
		return "", false, err
	}
	res, err = t.cloneFromMirror(ctx, r.ID, w, dir)
	if err != nil {
		return "", false, err
	}
	if err := commandFailed("clone", res); err != nil {
		return "", false, err
	}
	return dir, true, nil
}

// repoDir はリポジトリ fullName(owner/name)を clone する作業場所の中のディレクトリ。名前が同じで owner の違う
// リポジトリが重ならないよう、owner の下に置く。
func repoDir(fullName string) string {
	return workspaceDir + "/" + fullName
}

// registeredRepo は run のプロジェクトに登録したリポジトリから名前(owner/name。大文字小文字を区別しない)で探す。
// 無ければ toolInputError。
func (t *Tools) registeredRepo(ctx context.Context, r agentrun.Run, fullName string) (project.WorkRepository, error) {
	repos, err := t.workRepos.WorkRepositoriesFor(ctx, r.WorkspaceID, r.ProjectID)
	if err != nil {
		return project.WorkRepository{}, err
	}
	want := strings.TrimSpace(cleanText(fullName))
	for _, w := range repos {
		if strings.EqualFold(w.FullName, want) {
			return w, nil
		}
	}
	return project.WorkRepository{}, toolInputError{msg: fmt.Sprintf("%q はこのプロジェクトに登録されていません。list_repositories にあるリポジトリを指定してください", want)}
}

// targetRepo は道具が扱うリポジトリ fullName(大文字小文字を区別しない)を決める。run のプロジェクトに登録したリポジトリなら
// (w, true, nil)で、w は今の App のインストールにつなぎ直したもの(Relink。つなぎ直したとき、名前が変わっていれば今の
// 名前になる)。無ければ、タスクに紐づいた PR(状態を問わない)のリポジトリから探し、ワークスペースの App のインストールで
// 引いたリポジトリがその PR のリポジトリと同じなら (w, false, nil)。どちらでもなければ toolInputError。インストールから
// 見えなければ toolInputError。GitHub の API を呼びうるので、トランザクションの外で呼ぶ。登録したかは、登録したリポジトリに
// だけ許す操作(新しいブランチへの push)を見分けるのに使う。
func (t *Tools) targetRepo(ctx context.Context, r agentrun.Run, fullName string) (project.WorkRepository, bool, error) {
	want := strings.TrimSpace(cleanText(fullName))
	repos, err := t.workRepos.WorkRepositoriesFor(ctx, r.WorkspaceID, r.ProjectID)
	if err != nil {
		return project.WorkRepository{}, false, err
	}
	for _, w := range repos {
		if !strings.EqualFold(w.FullName, want) {
			continue
		}
		w, err := t.workRepos.Relink(ctx, r.WorkspaceID, w)
		switch {
		case err == nil:
			return w, true, nil
		case errors.Is(err, domain.ErrValidation):
			return project.WorkRepository{}, false, toolInputError{msg: fmt.Sprintf(
				"%q はワークスペースの GitHub App のインストールから見えません。GitHub 連携の設定で、App がこのリポジトリに入っているかを確かめるよう頼んでください", want)}
		case !errors.Is(err, domain.ErrNotFound): // ErrNotFound は、つなぎ直す間に登録が消えたこと(登録されていないものとして続ける)。
			return project.WorkRepository{}, false, err
		}
	}
	prs, err := t.pullRequests.PullRequestsAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return project.WorkRepository{}, false, err
	}
	var linked []github.RepositoryID
	for _, v := range prs {
		if strings.EqualFold(prRepoName(v), want) {
			linked = append(linked, v.PullRequest.Repository)
		}
	}
	if len(linked) > 0 {
		choice, err := t.repos.ResolveRepository(ctx, r.WorkspaceID, want)
		if errors.Is(err, domain.ErrValidation) {
			return project.WorkRepository{}, false, toolInputError{msg: fmt.Sprintf("%q はワークスペースの GitHub App のインストールから見えません", want)}
		}
		if err != nil {
			return project.WorkRepository{}, false, err
		}
		if slices.Contains(linked, github.RepositoryID(choice.ID)) {
			// 別のプロジェクトへ移したタスクの PR は、移す前のプロジェクトのリポジトリを指しうる。依頼者がそのプロジェクトから
			// 外れていれば、紐づけだけで元のリポジトリに届かせない。断る文は、紐づいていないときと同じにする(依頼者が見られない
			// プロジェクトに登録があることを明かさない)。
			usable, err := t.workRepos.RepositoryUsableBy(ctx, r.Requester, r.WorkspaceID, choice.ID)
			if err != nil {
				return project.WorkRepository{}, false, err
			}
			if !usable {
				return project.WorkRepository{}, false, notRegisteredNorLinked(want)
			}
			return project.WorkRepository{GitHubRepositoryID: choice.ID, FullName: choice.FullName, InstallationID: choice.InstallationID}, false, nil
		}
	}
	return project.WorkRepository{}, false, notRegisteredNorLinked(want)
}

// notRegisteredNorLinked は、登録も紐づけも無いリポジトリ want を断る文。紐づいていても依頼者が使えないリポジトリ
// (RepositoryUsableBy が false)にも同じ文を返し、見られないプロジェクトの登録を明かさない。
func notRegisteredNorLinked(want string) toolInputError {
	return toolInputError{msg: fmt.Sprintf(
		"%q はこのプロジェクトに登録されておらず、このタスクに紐づいた PR のリポジトリでもありません。list_repositories にあるリポジトリか、list_pull_requests にある PR のリポジトリを指定してください", want)}
}

// bindInstallation は run の行を押さえて、run が扱うインストールを installation に決める(違えば ErrValidation)。
func (t *Tools) bindInstallation(ctx context.Context, id agentrun.ID, installation int64) error {
	return t.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := t.runs.FindForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if cur.InstallationID == installation {
			return nil
		}
		cur, err = cur.BindInstallation(installation)
		if err != nil {
			return err
		}
		return t.runs.Save(ctx, cur)
	})
}

type runCommandInput struct {
	Command        *string `json:"command"`
	Workdir        *string `json:"workdir"`
	TimeoutSeconds *int    `json:"timeoutSeconds"`
}

// runCommand はコマンドを workdir で sh -c で動かす。コマンドと workdir はシェルの文に埋めず、引数で渡す。
func (t *Tools) runCommand(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in runCommandInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Command == nil || strings.TrimSpace(*in.Command) == "" {
		return "", "", toolInputError{msg: "command が要ります"}
	}
	dir := workspaceDir
	if in.Workdir != nil {
		var err error
		if dir, err = sandboxPath(*in.Workdir); err != nil {
			return "", "", err
		}
	}
	timeout := commandTimeout
	if in.TimeoutSeconds != nil {
		if *in.TimeoutSeconds <= 0 {
			return "", "", toolInputError{msg: "timeoutSeconds は 1 以上にしてください"}
		}
		// 上限で抑えてから時間に直す(大きな秒を先に掛けるとあふれて負や 0 になる)。
		timeout = time.Duration(min(*in.TimeoutSeconds, int(maxCommandTimeout/time.Second))) * time.Second
	}
	res, err := t.sandbox.Exec(ctx, r.ID, ExecCommand{
		Args:    []string{"sh", "-c", `cd -- "$1" && exec sh -c "$2"`, "sh", dir, *in.Command},
		Timeout: timeout,
	})
	if err != nil {
		return "", "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "終了コード: %d\n", res.ExitCode)
	if res.TimedOut {
		fmt.Fprintf(&b, "時間の上限(%d 秒)を過ぎたので止めました。\n", int(timeout.Seconds()))
	}
	writeStream(&b, "stdout", res.Stdout)
	writeStream(&b, "stderr", res.Stderr)
	command := strings.Join(strings.Fields(cleanText(*in.Command)), " ")
	summary := fmt.Sprintf("コマンド `%s` を実行した(終了コード %d)", truncate(command, maxCommandInSummary), res.ExitCode)
	return strings.TrimSuffix(b.String(), "\n"), summary, nil
}

// writeStream は出力 out の末尾 maxToolOutput 文字を、見出し name を付けて b に書く。
func writeStream(b *strings.Builder, name string, out []byte) {
	s := cleanText(string(out))
	n := utf8.RuneCountInString(s)
	if n > maxToolOutput {
		fmt.Fprintf(b, "--- %s(末尾 %d 文字。前の %d 文字は省略) ---\n", name, maxToolOutput, n-maxToolOutput)
		s = string([]rune(s)[n-maxToolOutput:])
	} else {
		fmt.Fprintf(b, "--- %s ---\n", name)
	}
	b.WriteString(s)
	if s != "" && !strings.HasSuffix(s, "\n") {
		b.WriteByte('\n')
	}
}

type readFileInput struct {
	Path   *string `json:"path"`
	Offset *int    `json:"offset"`
	Limit  *int    `json:"limit"`
}

func (t *Tools) readFile(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in readFileInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	p, err := requiredPath(in.Path)
	if err != nil {
		return "", "", err
	}
	offset, limit := 1, readFileLimit
	if in.Offset != nil {
		offset = *in.Offset
	}
	if in.Limit != nil {
		limit = *in.Limit
	}
	if offset < 1 || limit < 1 {
		return "", "", toolInputError{msg: "offset と limit は 1 以上にしてください"}
	}
	res, err := t.sandbox.Exec(ctx, r.ID, ExecCommand{
		Args: []string{
			"sh", "-c", `[ -f "$1" ] || { echo "ファイルがありません: $1" >&2; exit 1; }; tail -n "+$2" -- "$1" | head -n "$3"`,
			"sh", p, strconv.Itoa(offset), strconv.Itoa(limit),
		},
		Timeout: fileTimeout,
	})
	if err != nil {
		return "", "", err
	}
	if err := commandFailed("読み取り", res); err != nil {
		return "", "", err
	}
	content := cleanText(string(res.Stdout))
	if utf8.RuneCountInString(content) > maxToolOutput {
		content = truncate(content, maxToolOutput) + "\n(長いので、ここから先は省略しました。offset と limit で範囲を狭めて読んでください)"
	}
	return content, p + " を読んだ", nil
}

type writeFileInput struct {
	Path    *string `json:"path"`
	Content *string `json:"content"`
}

func (t *Tools) writeFile(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in writeFileInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	p, err := requiredPath(in.Path)
	if err != nil {
		return "", "", err
	}
	if in.Content == nil {
		return "", "", toolInputError{msg: "content が要ります"}
	}
	if err := t.write(ctx, r.ID, p, []byte(*in.Content)); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("%s に書きました(%d バイト)。", p, len(*in.Content)), p + " を書いた", nil
}

// write はファイル p に content を書く(無いディレクトリは作る)。内容は標準入力で、パスは引数で渡す。
func (t *Tools) write(ctx context.Context, id agentrun.ID, p string, content []byte) error {
	res, err := t.sandbox.Exec(ctx, id, ExecCommand{
		Args:    []string{"sh", "-c", `mkdir -p -- "$(dirname -- "$1")" && cat > "$1"`, "sh", p},
		Stdin:   content,
		Timeout: fileTimeout,
	})
	if err != nil {
		return err
	}
	return commandFailed("書き込み", res)
}

type replaceInput struct {
	Path *string `json:"path"`
	Old  *string `json:"old"`
	New  *string `json:"new"`
}

// replaceInFile はファイルを読み、old がちょうど 1 回現れるときだけ new に置き換えて書き戻す。作業場所の Exec は
// 出力の末尾だけを持つので、大きさを先に読んで、全部を読めたときだけ書き戻す(切れた中身で上書きしない)。
func (t *Tools) replaceInFile(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in replaceInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	p, err := requiredPath(in.Path)
	if err != nil {
		return "", "", err
	}
	if in.Old == nil || *in.Old == "" || in.New == nil {
		return "", "", toolInputError{msg: "old(空でない)と new が要ります"}
	}
	res, err := t.sandbox.Exec(ctx, r.ID, ExecCommand{
		Args:    []string{"sh", "-c", `[ -f "$1" ] || { echo "ファイルがありません: $1" >&2; exit 1; }; wc -c < "$1" && cat -- "$1"`, "sh", p},
		Timeout: fileTimeout,
	})
	if err != nil {
		return "", "", err
	}
	if err := commandFailed("読み取り", res); err != nil {
		return "", "", err
	}
	sizeLine, body, _ := bytes.Cut(res.Stdout, []byte("\n"))
	size, err := strconv.Atoi(strings.TrimSpace(string(sizeLine)))
	if err != nil || size != len(body) {
		return "", "", toolInputError{msg: "ファイルを全部は読めませんでした。run_command で直してください"}
	}
	if size > maxEditFileBytes {
		return "", "", toolInputError{msg: fmt.Sprintf("ファイルが大きすぎます(%d バイトまで)。run_command で直してください", maxEditFileBytes)}
	}
	switch n := bytes.Count(body, []byte(*in.Old)); n {
	case 1:
	case 0:
		return "", "", toolInputError{msg: "old がファイルにありません"}
	default:
		return "", "", toolInputError{msg: fmt.Sprintf("old がファイルに %d 回現れます。前後の行を含めて、1 回だけ現れる文字列にしてください", n)}
	}
	if err := t.write(ctx, r.ID, p, bytes.Replace(body, []byte(*in.Old), []byte(*in.New), 1)); err != nil {
		return "", "", err
	}
	return p + " を置き換えました。", p + " を置き換えた", nil
}

type listFilesInput struct {
	Path  *string `json:"path"`
	Depth *int    `json:"depth"`
}

func (t *Tools) listFiles(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in listFilesInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	p, err := requiredPath(in.Path)
	if err != nil {
		return "", "", err
	}
	depth := listFilesDepth
	if in.Depth != nil {
		if *in.Depth < 1 {
			return "", "", toolInputError{msg: "depth は 1 以上にしてください"}
		}
		depth = min(*in.Depth, maxListFilesDepth)
	}
	res, err := t.sandbox.Exec(ctx, r.ID, ExecCommand{
		Args:    []string{"find", p, "-mindepth", "1", "-maxdepth", strconv.Itoa(depth), "-name", ".git", "-prune", "-o", "-print"},
		Timeout: fileTimeout,
	})
	if err != nil {
		return "", "", err
	}
	if err := commandFailed("一覧", res); err != nil {
		return "", "", err
	}
	lines := strings.Split(strings.TrimSpace(cleanText(string(res.Stdout))), "\n")
	slices.Sort(lines)
	content := strings.Join(lines, "\n")
	if utf8.RuneCountInString(content) > maxToolOutput {
		content = truncate(content, maxToolOutput) + "\n(多いので、ここから先は省略しました。path を狭めるか depth を減らしてください)"
	}
	return content, p + " の一覧を読んだ", nil
}

// commandFailed は道具の中で動かしたコマンド(clone・ファイルの読み書き)が時間切れか 0 以外で終わったとき、
// stderr の末尾を付けた toolInputError を返す(is_error にして run は続ける)。
func commandFailed(what string, res ExecResult) error {
	if res.TimedOut {
		return toolInputError{msg: what + "が時間の上限を過ぎました"}
	}
	if res.ExitCode == 0 {
		return nil
	}
	stderr := strings.TrimSpace(cleanText(string(res.Stderr)))
	if n := utf8.RuneCountInString(stderr); n > maxErrorInSummary*10 {
		stderr = string([]rune(stderr)[n-maxErrorInSummary*10:])
	}
	return toolInputError{msg: fmt.Sprintf("%sが失敗しました(終了コード %d): %s", what, res.ExitCode, stderr)}
}

// requiredPath は必須の path を sandboxPath で確かめる。
func requiredPath(p *string) (string, error) {
	if p == nil {
		return "", toolInputError{msg: "path が要ります"}
	}
	return sandboxPath(*p)
}

// sandboxPath は p を /workspace の下の絶対パスにする。相対パスは /workspace から。.. を含むもの・/workspace の外を
// 指すもの・空は toolInputError。返すパスは / で始まるので、コマンドの引数に渡しても - の選択肢にならない。
// シンボリックリンクはたどらない(run_command はどこでも読めるので、ここは誤りを防ぐためのもの)。
func sandboxPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", toolInputError{msg: "path が空です"}
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return "", toolInputError{msg: "path に .. は使えません"}
	}
	if !path.IsAbs(p) {
		p = path.Join(workspaceDir, p)
	}
	p = path.Clean(p)
	if p != workspaceDir && !strings.HasPrefix(p, workspaceDir+"/") {
		return "", toolInputError{msg: "path は " + workspaceDir + " の下にしてください"}
	}
	return p, nil
}

// cleanText は s を DB に保存でき、モデルに返せる文にする(壊れた UTF-8 を置き換え、NUL を除く)。
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
}

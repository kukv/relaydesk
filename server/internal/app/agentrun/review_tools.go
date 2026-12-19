package appagentrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

const (
	toolSubmitReview = "submit_review"

	// maxReviewSummaryRunes は submit_review の summary の長さの上限(文字数)。
	maxReviewSummaryRunes = 4000
)

// reviewTools はレビューの run に渡す道具。読む道具と submit_review だけで、push・PR の作成・タスクの書き換え・コメント・
// 質問・提案は渡さない。
var reviewTools = []string{
	toolReadTask, toolListRepositories, toolCloneRepository, toolRunCommand, toolReadFile, toolListFiles,
	toolListPullRequests, toolReadPullRequest, toolReadJobLog, toolCheckoutPullRequest, toolSubmitReview,
}

// errReviewerUnavailable はレビュー用の App が使えないことを、モデルから依頼者に伝えさせる文。
var errReviewerUnavailable = toolInputError{msg: "レビュー用の GitHub App が無いか、PR のリポジトリに入っていないため、レビューを書けません。" +
	"ワークスペースの管理者に、設定の「GitHub 連携」を確かめるよう頼むことを、最後の応答に書いて終えてください"}

// reviewMarker は run id が書いたレビューの本文に入れる目印。GitHub に書いた直後に落ちた run が、書いたかを確かめるのに使う。
func reviewMarker(id agentrun.ID) string {
	return "<!-- relaydesk:review:" + id.String() + " -->"
}

// gitHubActive は GitHub に書く文で崩すもの: 「@」と、それを表す文字参照(末尾のセミコロンが無いものも)と、HTML のコメントの
// 始まり。文字参照の後に数字が続く別の文字(&#640; など)にも当たるが、参照の字がそのまま見えるだけなので分けない。
var gitHubActive = regexp.MustCompile(`(?i)@|&(?:#0*64|#x0*40|commat)|<!--`)

// escapeGitHubText は s の gitHubActive の 1 文字目の後にゼロ幅スペース(U+200B)を入れ、GitHub がメンションとして扱って利用者に
// 通知を送ることと、HTML のコメントとして後ろの文を隠すことが無いようにする。
func escapeGitHubText(s string) string {
	return gitHubActive.ReplaceAllStringFunc(s, func(m string) string { return m[:1] + "\u200b" + m[1:] })
}

type submitReviewInput struct {
	Repository *string               `json:"repository"`
	Number     *int                  `json:"number"`
	Summary    *string               `json:"summary"`
	Findings   *[]reviewFindingInput `json:"findings"`
}

type reviewFindingInput struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Body     string `json:"body"`
}

// submitReview は run のレビューの流れに残っている PR に、レビュー用の App でコメントのレビューを 1 件書き、件数と
// コミットを記録する。GitHub はすべてレビュー用の App で呼び、無ければ書かない(実装用の App で代わりに書かない)。
//
// 二重に書かないよう、先に run の記録を、次に GitHub の目印を探し、どちらかがあれば書かずに成功を返す(目印だけなら、
// 記録を残す)。先頭や状態はその後で確かめる: 書いた直後に落ち、再開までに push やマージがあっても記録を失わないため。
// 書くのは、開いていて、フォークからでなく、実装用の App の Bot が出した(か run が直した Renovate の)PR で、先頭が checkout
// したコミットのままのものだけ。
func (t *Tools) submitReview(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in submitReviewInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil || in.Number == nil || in.Summary == nil || in.Findings == nil {
		return "", "", toolInputError{msg: "repository・number・summary・findings が要ります(指摘が無ければ findings は [] にしてください)"}
	}
	if !r.InFlow() {
		return "", "", toolInputError{msg: "この run はレビューの流れの中に無いので、レビューを書けません"}
	}
	want, number := strings.TrimSpace(cleanText(*in.Repository)), *in.Number
	saved, err := t.runs.RunReviews(ctx, r.ID)
	if err != nil {
		return "", "", err
	}
	if i := slices.IndexFunc(saved, func(x agentrun.RunReview) bool {
		return strings.EqualFold(x.FullName, want) && x.Number == number
	}); i >= 0 {
		content, summary := reviewResult(saved[i], "には、この run のレビューを書いてあります")
		return content, summary, nil
	}
	summary, findings, err := reviewContent(*in.Summary, *in.Findings)
	if err != nil {
		return "", "", err
	}
	flow, err := t.runs.FindFlow(ctx, r.Flow)
	if err != nil {
		return "", "", err
	}
	pr, err := flowPullRequest(flow, want, number)
	if err != nil {
		return "", "", err
	}
	sha, err := t.reviewedHead(ctx, r, pr)
	if err != nil {
		return "", "", err
	}
	api, installation, err := t.github.ReviewerForRepository(ctx, r.WorkspaceID, pr.RepositoryID)
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, appgithub.ErrReviewerNotInstalled) {
		return "", "", errReviewerUnavailable
	}
	if err != nil {
		return "", "", err
	}
	implementer, reviewer, err := t.github.AppBots(ctx, r.WorkspaceID, pr.InstallationID)
	if err != nil {
		return "", "", err
	}
	if reviewer == 0 {
		// Bot が分からないと目印を探せず、再開で二重に書きうる。
		return "", "", errReviewerUnavailable
	}

	review := agentrun.RunReview{
		RunID: r.ID, RepositoryID: pr.RepositoryID, FullName: pr.FullName, Number: pr.Number, SHA: sha, Summary: summary, Findings: findings,
	}
	review.GitHubReviewID, err = api.FindReview(ctx, installation, pr.FullName, pr.Number, reviewer, reviewMarker(r.ID))
	if errors.Is(err, domain.ErrNotFound) {
		if err := checkReviewable(ctx, api, installation, pr, implementer, sha); err != nil {
			return "", "", err
		}
		if err := t.checkFindingLines(ctx, r, pr, sha, findings); err != nil {
			return "", "", err
		}
		review.GitHubReviewID, err = t.writeReview(ctx, r, api, installation, flow.Round, review)
	}
	if err != nil {
		return "", "", err
	}
	if err := t.runs.SaveRunReview(ctx, review); err != nil {
		return "", "", err
	}
	content, line := reviewResult(review, "にレビューを書きました")
	return content, line, nil
}

// reviewContent は submit_review のまとめと指摘を、DB に保存できる文にしてから検証する(jsonb は NUL を受け付けず、GitHub に
// 書いた後の記録だけが失敗し続けるため)。
func reviewContent(rawSummary string, raw []reviewFindingInput) (string, []agentrun.Finding, error) {
	summary := strings.TrimSpace(cleanText(rawSummary))
	if n := utf8.RuneCountInString(summary); n == 0 || n > maxReviewSummaryRunes {
		return "", nil, toolInputError{msg: fmt.Sprintf("summary は 1〜%d 文字にしてください(%d 文字)", maxReviewSummaryRunes, n)}
	}
	findings := make([]agentrun.Finding, 0, len(raw))
	for _, f := range raw {
		findings = append(findings, agentrun.Finding{
			Path: cleanText(f.Path), Line: f.Line, Body: cleanText(f.Body), Severity: agentrun.Severity(f.Severity),
		})
	}
	findings, err := agentrun.NewFindings(findings)
	return summary, findings, err
}

// flowPullRequest は流れ f に残っている PR から、リポジトリの名前 want(大文字小文字を区別しない)と番号 number のものを
// 返す。無ければ、レビューする PR を並べた toolInputError。
func flowPullRequest(f agentrun.ReviewFlow, want string, number int) (agentrun.FlowPR, error) {
	open := f.Open()
	names := make([]string, 0, len(open))
	for _, p := range open {
		if strings.EqualFold(p.FullName, want) && p.Number == number {
			return p, nil
		}
		names = append(names, fmt.Sprintf("%s#%d", p.FullName, p.Number))
	}
	return agentrun.FlowPR{}, toolInputError{msg: fmt.Sprintf("%s#%d はこの run がレビューする PR ではありません。レビューする PR: %s", want, number, strings.Join(names, "・"))}
}

// reviewedHead は run が PR pr を checkout したときの先頭のコミットを返す。checkout していなければ toolInputError。
func (t *Tools) reviewedHead(ctx context.Context, r agentrun.Run, pr agentrun.FlowPR) (string, error) {
	branches, err := t.runs.Branches(ctx, r.ID)
	if err != nil {
		return "", err
	}
	for _, b := range branches {
		if b.RepositoryID == pr.RepositoryID && b.PullRequest == pr.Number && b.ExpectedHead != "" {
			return b.ExpectedHead, nil
		}
	}
	return "", toolInputError{msg: fmt.Sprintf("先に checkout_pull_request で %s の PR #%d を取り、変更を読んでください", pr.FullName, pr.Number)}
}

// reviewableAuthor は作者 author の PR を自動レビューしてよいかを返す。作者が実装用の App の Bot implementer(0 は分からない)
// か、run が push した(直した)PR(pushedByRun)で作者が許した bot(今は Renovate)のとき。人の PR は、run が push していても
// 見ない。作者が分からない(0)なら見ない。
func reviewableAuthor(author, implementer int64, pushedByRun bool) bool {
	if author == 0 {
		return false
	}
	return author == implementer || (pushedByRun && author == github.RenovateBotID)
}

// checkReviewable は GitHub で読んだ PR pr が、レビューを書いてよいものかを確かめる: checkPullRequestHead を通り、作者が
// reviewableAuthor を満たし(実装用の App の Bot implementer か、run が直した Renovate の PR)、先頭が checkout した sha の
// ままであること。違えば toolInputError。
func checkReviewable(ctx context.Context, api appgithub.API, installation int64, pr agentrun.FlowPR, implementer int64, sha string) error {
	head, err := api.PullRequestHead(ctx, installation, pr.FullName, pr.Number)
	if err != nil {
		return err
	}
	if err := checkPullRequestHead(head, project.WorkRepository{GitHubRepositoryID: pr.RepositoryID, FullName: pr.FullName}, pr.Number); err != nil {
		return err
	}
	if !reviewableAuthor(head.AuthorID, implementer, pr.PushedByRun) {
		return toolInputError{msg: fmt.Sprintf("%s の PR #%d は、エージェントが出した PR でも、エージェントが直した Renovate の PR でもないので、レビューを書けません", pr.FullName, pr.Number)}
	}
	if head.HeadSHA != sha {
		return toolInputError{msg: fmt.Sprintf("%s の PR #%d の先頭が checkout の後に変わったので、レビューを書きませんでした。checkout_pull_request でもう一度取り、変更を読み直してから書いてください", pr.FullName, pr.Number)}
	}
	return nil
}

// checkFindingLines は指摘 findings の行が、checkout したコミット sha のファイルの行数を超えていないかを、作業場所の git で確かめる。
// 超えるものがあれば、どれか(何番目・パス・行)と確かめ方を伝える toolInputError(モデルが直して呼び直せるように)。コミットに
// 無いパス(削除されたファイルなど)は、差分の外として本文に回るので断らない。行数を調べられなければ、断らずに進める
// (ここは書き間違いを減らす確かめで、調べられないことは書けない理由にならない)。
func (t *Tools) checkFindingLines(ctx context.Context, r agentrun.Run, pr agentrun.FlowPR, sha string, findings []agentrun.Finding) error {
	var paths []string
	for _, f := range findings {
		if !slices.Contains(paths, f.Path) {
			paths = append(paths, f.Path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	// 作業場所の作業ツリーはモデルが変えうるので、checkout したコミットの blob を読む。答えは path ごとに 1 行で、行数か、
	// ファイルでなければ -。
	script := `dir=$1; sha=$2; shift 2; for p in "$@"; do ` +
		`if [ "$(git -C "$dir" cat-file -t "$sha:$p" 2>/dev/null)" = blob ]; then git -C "$dir" cat-file blob "$sha:$p" | awk 'END{print NR}'; else echo -; fi; done`
	res, err := t.sandbox.Exec(ctx, r.ID, ExecCommand{
		Args:    append([]string{"sh", "-c", script, "sh", repoDir(pr.FullName), sha}, paths...),
		Timeout: fileTimeout,
	})
	counts := strings.Fields(string(res.Stdout))
	if err != nil || res.ExitCode != 0 || res.TimedOut || len(counts) != len(paths) {
		return nil
	}
	total := make(map[string]int, len(paths))
	for i, c := range counts {
		if n, err := strconv.Atoi(c); err == nil {
			total[paths[i]] = n
		}
	}
	var over []string
	for i, f := range findings {
		if n, ok := total[f.Path]; ok && f.Line > n {
			over = append(over, fmt.Sprintf("%d 番目 `%s` %d 行(ファイルは %d 行まで)", i+1, f.Path, f.Line, n))
		}
	}
	if len(over) == 0 {
		return nil
	}
	return toolInputError{msg: "変更後のファイルに無い行への指摘があるので、レビューを書きませんでした: " + strings.Join(over, "、") +
		"。line は変更後のファイルの行番号で、git diff の出力の中の位置ではありません。read_file か cat -n <ファイル> でその行を確かめ、直して submit_review を呼び直してください"}
}

// writeReview はレビュー review を round 回目のものとして GitHub に書き、その ID を返す。差分の外の行が 1 件でもあると
// GitHub は全体を断るので、差分の中の指摘だけを行ごとに付け、外のものは本文に入れる。それでも断られたら(ErrValidation)、
// すべてを本文に入れて 1 回だけ出し直す。
func (t *Tools) writeReview(ctx context.Context, r agentrun.Run, api appgithub.API, installation int64, round int, review agentrun.RunReview) (int64, error) {
	v, _, err := t.tasks.ReadAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return 0, err
	}
	self := principal.Principal{Kind: principal.KindAgent, ID: uuid.UUID(r.AgentID)}
	people, _, err := t.names.Names(ctx, r.WorkspaceID, []principal.Principal{self}, nil)
	if err != nil {
		return 0, err
	}
	name, ok := people[self]
	if !ok {
		name = unknownName
	}
	lines, err := api.ReviewableLines(ctx, installation, review.FullName, review.Number)
	if err != nil {
		return 0, err
	}
	var (
		comments []github.NewReviewComment
		outside  []agentrun.Finding
	)
	for _, f := range review.Findings {
		if lines[f.Path][f.Line] {
			comments = append(comments, github.NewReviewComment{Path: f.Path, Line: f.Line, Body: escapeGitHubText(severityLabel(f.Severity) + " " + f.Body)})
		} else {
			outside = append(outside, f)
		}
	}
	title := fmt.Sprintf("**@%s のレビュー**(%s、%d 回目)", name, v.Key.String(), round)
	id, err := api.CreateReview(ctx, installation, review.FullName, review.Number, review.SHA, reviewBodyText(title, review, outside), comments)
	if errors.Is(err, domain.ErrValidation) && len(comments) > 0 {
		id, err = api.CreateReview(ctx, installation, review.FullName, review.Number, review.SHA, reviewBodyText(title, review, review.Findings), nil)
	}
	return id, err
}

// reviewBodyText は GitHub に書くレビューの本文。見出し title・件数・まとめ・差分の外の指摘 outside(無ければ節を出さない)・
// 目印を並べる。
func reviewBodyText(title string, review agentrun.RunReview, outside []agentrun.Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n\n%s\n\n", title, findingCounts(review), review.Summary)
	if len(outside) > 0 {
		b.WriteString("### 差分の外の指摘\n")
		for _, f := range outside {
			fmt.Fprintf(&b, "- %s `%s` %d 行: %s\n", severityLabel(f.Severity), f.Path, f.Line, f.Body)
		}
		b.WriteString("\n")
	}
	// 目印は HTML のコメントなので、崩した後に足す。
	return escapeGitHubText(b.String()) + reviewMarker(review.RunID)
}

func severityLabel(s agentrun.Severity) string {
	if s.IsMust() {
		return "**【直すべき】**"
	}
	return "**【任意】**"
}

func findingCounts(r agentrun.RunReview) string {
	must, optional := r.Counts()
	return fmt.Sprintf("直すべき %d 件、任意 %d 件", must, optional)
}

// reviewResult は submit_review の結果の文と、タイムラインの要約。did は PR の後に続ける文。
func reviewResult(r agentrun.RunReview, did string) (content, summary string) {
	return fmt.Sprintf("%s の PR #%d %s(%s)。", r.FullName, r.Number, did, findingCounts(r)),
		fmt.Sprintf("%s の PR #%d をレビューした(%s)", r.FullName, r.Number, findingCounts(r))
}

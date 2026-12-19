package agentrun

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// maxBranchSlug はブランチ名のタイトルのスラッグの上限(文字数)。
const maxBranchSlug = 40

// BranchName はタスクのキー key とタイトル title から、エージェントが push するブランチの名前を作る。画面の
// branchName(web/src/features/task/branchName.ts)と同じ結果にする: キーを小文字にし、タイトルの英数字だけを
// スラッグにして続ける。スラッグは 40 文字までで、末尾の - は残さない。スラッグが空ならキーの小文字だけ。
func BranchName(key, title string) string {
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(title) {
		if ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
			b.WriteRune(c)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > maxBranchSlug {
		slug = slug[:maxBranchSlug]
	}
	slug = strings.TrimRight(slug, "-")
	prefix := strings.ToLower(key)
	if slug == "" {
		return prefix
	}
	return prefix + "-" + slug
}

// WithSuffix は名前 name が使われていたときの n 番目の候補を返す。n が 1 なら name、2 以上なら name-vn。番号の前に v を
// 置くのは、name-2 だと末尾の語と合わさってタスクのキーの形(REWRITE-2)になり、PR がそのタスクを閉じるため。
func WithSuffix(name string, n int) string {
	if n <= 1 {
		return name
	}
	return name + "-v" + strconv.Itoa(n)
}

// CheckPushPaths は push するコミットが変えるパス paths を確かめる。.github/workflows/ の下(大文字小文字を区別しない)・
// .github と .github/workflows そのものを変えるなら ErrValidation(エージェントに CI を書き換えさせない)。AI エージェント
// 向けの指示ファイル(どの階層の CLAUDE.md・CLAUDE.local.md・AGENTS.md・.mcp.json と、.claude・.agents の段を含むパス。
// 大文字小文字を区別しない)を
// 変えるのも ErrValidation(書き換えた指示や hooks が、ブランチを開いた人や後のエージェントの動きを決めてしまうため)。
// どの階層の .env・.env.*(ひな形の .env.example・.env.sample・.env.template は除く)を変えるのも ErrValidation(秘密を
// 書いたファイルをコミットさせない)。
// 形の崩れたパス(空・絶対パス・. や .. や空の段を含む)も、どこを指すか決められないので ErrValidation。
func CheckPushPaths(paths []string) error {
	for _, p := range paths {
		if p == "" || path.IsAbs(p) || path.Clean(p) != p || strings.HasPrefix(p, "./") || p == "." ||
			strings.Contains("/"+p+"/", "/../") || strings.Contains("/"+p+"/", "/./") {
			return fmt.Errorf("%w: パスの形が正しくありません: %q", domain.ErrValidation, p)
		}
		lower := strings.ToLower(p)
		if lower == ".github" || lower == ".github/workflows" || strings.HasPrefix(lower, ".github/workflows/") {
			return fmt.Errorf("%w: .github/workflows/ を変えるコミットは push できません(%q)", domain.ErrValidation, p)
		}
		if isEnvFile(lower) {
			return fmt.Errorf("%w: .env ファイル(.env・.env.*。.env.example・.env.sample・.env.template は除く)を変えるコミットは push できません(%q)",
				domain.ErrValidation, p)
		}
		if isAgentInstructionPath(lower) {
			return fmt.Errorf("%w: AI エージェント向けの指示ファイル(CLAUDE.md・CLAUDE.local.md・AGENTS.md・.mcp.json・.claude/・.agents/)を変えるコミットは push できません(%q)",
				domain.ErrValidation, p)
		}
	}
	return nil
}

// envTemplates は .env の形でも、秘密を書かないひな形として push してよいファイル名(小文字)。
var envTemplates = []string{".env.example", ".env.sample", ".env.template"}

// isEnvFile は小文字にしたパス lower が、どの階層かの .env か .env.*(ひな形を除く)かを返す。
func isEnvFile(lower string) bool {
	name := path.Base(lower)
	if name != ".env" && !strings.HasPrefix(name, ".env.") {
		return false
	}
	return !slices.Contains(envTemplates, name)
}

// isAgentInstructionPath は小文字にしたパス lower が、AI エージェント向けの指示ファイルか、その置き場所の下かを返す。
func isAgentInstructionPath(lower string) bool {
	segs := strings.Split(lower, "/")
	switch segs[len(segs)-1] {
	case "claude.md", "claude.local.md", "agents.md", ".mcp.json":
		return true
	}
	return slices.ContainsFunc(segs, func(s string) bool { return s == ".claude" || s == ".agents" })
}

// CheckPushTarget はブランチ branch に push してよいかを確かめる。リポジトリの既定のブランチ defaultBranch と、
// 保護されたブランチ(protected)には push しない(ErrValidation)。
func CheckPushTarget(branch, defaultBranch string, protected bool) error {
	if branch == defaultBranch {
		return fmt.Errorf("%w: 既定のブランチ %s には push できません", domain.ErrValidation, branch)
	}
	if protected {
		return fmt.Errorf("%w: 保護されたブランチ %s には push できません", domain.ErrValidation, branch)
	}
	return nil
}

// maxHeadMoves は PR のブランチの先頭が作業中に変わった回数がここに達したら、その PR への push をやめる回数。
const maxHeadMoves = 2

// IsPullRequest は既存の PR のブランチであることを表す(run が切ったブランチではない)。
func (b Branch) IsPullRequest() bool { return b.PullRequest != 0 }

// CheckedOut は checkout で取ったブランチの先頭を head に決める。HeadMoves は残す(取り直しで 2 回続いたことを数えるため)。
// push した印も残す(取り直しても、run が push したことは変わらない)。
func (b Branch) CheckedOut(head string) Branch {
	b.ExpectedHead = head
	return b
}

// Pushed は push した結果の先頭を head に決め、run が push した印を付ける。HeadMoves は 0 に戻す。
func (b Branch) Pushed(head string) Branch {
	b.ExpectedHead = head
	b.HeadMoves = 0
	b.PushedByRun = true
	return b
}

// GaveUp は先頭が作業中に 2 回続けて変わり、この PR への push をやめたことを表す。
func (b Branch) GaveUp() bool { return b.HeadMoves >= maxHeadMoves }

// CheckHead は GitHub のブランチの先頭 head が ExpectedHead のままかを確かめる。変わっていれば HeadMoves を 1 足した
// Branch と ErrConflict を返す。やめた後は head が同じでも ErrConflict。エラーの文はそのままエージェントに返す。
func (b Branch) CheckHead(head string) (Branch, error) {
	if b.GaveUp() {
		return b, errHeadGaveUp()
	}
	if head == b.ExpectedHead {
		return b, nil
	}
	b.HeadMoves++
	if b.GaveUp() {
		return b, errHeadGaveUp()
	}
	return b, fmt.Errorf("%w: PR のブランチの先頭が checkout の後に変わりました(%s → %s)。checkout_pull_request でもう一度取ってから、作業をやり直してください",
		domain.ErrConflict, shortSHA(b.ExpectedHead), shortSHA(head))
}

func errHeadGaveUp() error {
	return fmt.Errorf("%w: PR のブランチの先頭が 2 回続けて作業中に変わったので、この PR への push はやめます。そのことを最後の応答に書いて終えてください",
		domain.ErrConflict)
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

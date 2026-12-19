package agentrun_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestBranchName_MatchesWeb(t *testing.T) {
	cases := []struct {
		key, title, want string
	}{
		{"MDPJ-20", "Login screen rewrite", "mdpj-20-login-screen-rewrite"},
		{"MDPJ-20", "", "mdpj-20"},
		{"MDPJ-20", "ログイン画面", "mdpj-20"},
		{"MDPJ-20", "  --Fix: API (v2)!! --", "mdpj-20-fix-api-v2"},
		// 40 文字で切ると末尾が - になるので除く
		{"A-1", "abcdefghij abcdefghij abcdefghij abcdef ghijk", "a-1-abcdefghij-abcdefghij-abcdefghij-abcdef"},
		{"A-1", "abcdefghij abcdefghij abcdefghij abcdefg hijk", "a-1-abcdefghij-abcdefghij-abcdefghij-abcdefg"},
		{"A-1", "Ünïcode Straße", "a-1-n-code-stra-e"},
	}
	for _, c := range cases {
		if got := agentrun.BranchName(c.key, c.title); got != c.want {
			t.Errorf("BranchName(%q, %q) = %q, want %q", c.key, c.title, got, c.want)
		}
	}
	long := agentrun.BranchName("MDPJ-20", strings.Repeat("word ", 20))
	if slug := strings.TrimPrefix(long, "mdpj-20-"); len(slug) > 40 || strings.HasSuffix(slug, "-") {
		t.Errorf("長いタイトルのブランチ名 = %q", long)
	}
}

func TestWithSuffix(t *testing.T) {
	if got := agentrun.WithSuffix("mdpj-20-x", 1); got != "mdpj-20-x" {
		t.Errorf("n=1: %q", got)
	}
	if got := agentrun.WithSuffix("mdpj-20-x", 2); got != "mdpj-20-x-v2" {
		t.Errorf("n=2: %q", got)
	}
	// 番号は末尾の語と合わさってキーの形(REWRITE-2)にならない
	if keys := github.ExtractKeys(agentrun.WithSuffix("mdpj-20-login-screen-rewrite", 2)); len(keys) != 1 || keys[0].String() != "MDPJ-20" {
		t.Errorf("番号を付けた名前のキー = %v", keys)
	}
}

func TestCheckPushPaths(t *testing.T) {
	ok := [][]string{
		{"README.md", "src/main.go"},
		{".github/CODEOWNERS", ".github/dependabot.yml"},
		{"docs/.github/workflows/x.yml"},
		{".github/workflowsx/a.yml"},
		{"docs/claude.md.bak", "src/claude/x.go", ".claudeignore", "AGENTS.mdx", "docs/agents/x.md", "mcp.json", ".mcp.json.example"},
		{".env.example", "web/.env.sample", ".env.template", ".ENV.EXAMPLE", "docs/env.md", ".envrc.md", "x.env"},
		nil,
	}
	for _, paths := range ok {
		if err := agentrun.CheckPushPaths(paths); err != nil {
			t.Errorf("CheckPushPaths(%q) = %v", paths, err)
		}
	}
	ng := [][]string{
		{"README.md", ".github/workflows/ci.yml"},
		{".github/workflows/sub/deploy.yaml"},
		{".GitHub/Workflows/ci.yml"},
		{".github/workflows"},
		{".github"},
		{"./.github/workflows/ci.yml"},
		{".github//workflows/ci.yml"},
		{"/.github/workflows/ci.yml"},
		{"a/../.github/workflows/ci.yml"},
		{""},
		{"CLAUDE.md"},
		{"claude.md"},
		{"docs/CLAUDE.md"},
		{"AGENTS.md"},
		{"web/agents.md"},
		{".claude"},
		{".claude/settings.json"},
		{"pkg/.claude/x"},
		{".agents/skills/a/SKILL.md"},
		{".Agents/x"},
		{".mcp.json"},
		{"web/.MCP.json"},
		{"CLAUDE.local.md"},
		{"pkg/claude.local.md"},
		{".env"},
		{"server/.env"},
		{".env.local"},
		{"web/.ENV.production"},
	}
	for _, paths := range ng {
		if err := agentrun.CheckPushPaths(paths); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("CheckPushPaths(%q) = %v, want ErrValidation", paths, err)
		}
	}
	err := agentrun.CheckPushPaths([]string{".github/workflows/ci.yml"})
	if err == nil || !strings.Contains(err.Error(), ".github/workflows/ を変えるコミットは push できません") {
		t.Errorf("message = %v", err)
	}
	err = agentrun.CheckPushPaths([]string{"server/.env"})
	if err == nil || !strings.Contains(err.Error(), ".env") || strings.Contains(err.Error(), "AI エージェント") {
		t.Errorf("message = %v", err)
	}
	err = agentrun.CheckPushPaths([]string{"docs/CLAUDE.md"})
	if err == nil || !strings.Contains(err.Error(), "AI エージェント向けの指示ファイル") {
		t.Errorf("message = %v", err)
	}
}

func TestCheckPushTarget(t *testing.T) {
	if err := agentrun.CheckPushTarget("mdpj-20-x", "main", false); err != nil {
		t.Errorf("通常のブランチ: %v", err)
	}
	if err := agentrun.CheckPushTarget("main", "main", false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("既定のブランチ: %v", err)
	}
	if err := agentrun.CheckPushTarget("release", "main", true); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("保護されたブランチ: %v", err)
	}
}

func TestBranch_CheckHead(t *testing.T) {
	const a, b = "aaaaaaa1111", "bbbbbbb2222"
	same, err := agentrun.Branch{ExpectedHead: a}.CheckHead(a)
	if err != nil || same != (agentrun.Branch{ExpectedHead: a}) {
		t.Errorf("same head = %+v, %v", same, err)
	}

	first, err := agentrun.Branch{ExpectedHead: a}.CheckHead(b)
	if !errors.Is(err, domain.ErrConflict) || first.HeadMoves != 1 || !strings.Contains(err.Error(), "checkout_pull_request") {
		t.Errorf("first move = %+v, %v", first, err)
	}
	if first.GaveUp() {
		t.Error("gave up after one move")
	}

	second, err := agentrun.Branch{ExpectedHead: a, HeadMoves: 1}.CheckHead(b)
	if !errors.Is(err, domain.ErrConflict) || second.HeadMoves != 2 || !strings.Contains(err.Error(), "push はやめます") {
		t.Errorf("second move = %+v, %v", second, err)
	}

	gaveUp := agentrun.Branch{ExpectedHead: a, HeadMoves: 2}
	if _, err := gaveUp.CheckHead(a); !errors.Is(err, domain.ErrConflict) || !gaveUp.GaveUp() {
		t.Errorf("after giving up err = %v", err)
	}
}

func TestBranch_CheckedOutKeepsMoves(t *testing.T) {
	got := agentrun.Branch{ExpectedHead: "a", HeadMoves: 1}.CheckedOut("b")
	if got.ExpectedHead != "b" || got.HeadMoves != 1 {
		t.Errorf("CheckedOut = %+v", got)
	}
}

func TestBranch_PushedResetsMoves(t *testing.T) {
	got := agentrun.Branch{ExpectedHead: "a", HeadMoves: 1}.Pushed("b")
	if got.ExpectedHead != "b" || got.HeadMoves != 0 {
		t.Errorf("Pushed = %+v", got)
	}
}

// push すると「run が push した」印が付き、checkout で取り直しても印は残る。checkout しただけでは付かない。
func TestBranch_PushedByRun(t *testing.T) {
	checkedOut := agentrun.Branch{PullRequest: 42}.CheckedOut("a")
	if checkedOut.PushedByRun {
		t.Errorf("CheckedOut = %+v, want not pushed", checkedOut)
	}
	pushed := checkedOut.Pushed("b")
	if !pushed.PushedByRun {
		t.Errorf("Pushed = %+v, want pushed", pushed)
	}
	if again := pushed.CheckedOut("c"); !again.PushedByRun {
		t.Errorf("CheckedOut after push = %+v, want still pushed", again)
	}
}

func TestBranch_IsPullRequest(t *testing.T) {
	if (agentrun.Branch{}).IsPullRequest() || !(agentrun.Branch{PullRequest: 3}).IsPullRequest() {
		t.Error("IsPullRequest mismatch")
	}
}

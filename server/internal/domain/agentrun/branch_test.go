package agentrun_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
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
	if got := agentrun.WithSuffix("mdpj-20-x", 2); got != "mdpj-20-x-2" {
		t.Errorf("n=2: %q", got)
	}
}

func TestCheckPushPaths(t *testing.T) {
	ok := [][]string{
		{"README.md", "src/main.go"},
		{".github/CODEOWNERS", ".github/dependabot.yml"},
		{"docs/.github/workflows/x.yml"},
		{".github/workflowsx/a.yml"},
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

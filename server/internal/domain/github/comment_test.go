package github_test

import (
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestRenderLinkComment(t *testing.T) {
	ws := workspace.NewID()
	k20, _ := task.ParseKey("MDPJ-20")
	k21, _ := task.ParseKey("MDPJ-21")
	got := github.RenderLinkComment("https://relaydesk.example", ws, []github.CommentLink{
		{Key: k20, Kind: github.LinkCloses}, {Key: k21, Kind: github.LinkRefs},
	})
	want := "**relaydesk のタスク**\n" +
		"- [MDPJ-20](https://relaydesk.example/w/" + ws.String() + "/tasks/MDPJ-20)(閉じる)\n" +
		"- [MDPJ-21](https://relaydesk.example/w/" + ws.String() + "/tasks/MDPJ-21)(参照)"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := github.RenderLinkComment("https://relaydesk.example", ws, nil); got != "**relaydesk のタスク**\n紐づいたタスクはありません" {
		t.Fatalf("empty: %q", got)
	}
}

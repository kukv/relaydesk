package search_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/search"
)

func TestNewQuery(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"通常", "ログイン", true},
		{"前後の空白は取る", "  abc  ", true},
		{"空", "", false},
		{"空白だけ", " \t\u3000 ", false},
		{"100 文字", strings.Repeat("あ", 100), true},
		{"101 文字", strings.Repeat("あ", 101), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := search.NewQuery(tt.raw)
			if tt.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.ok && !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("got %v, want ErrValidation", err)
			}
		})
	}
	q, _ := search.NewQuery("  abc  ")
	if q.String() != "abc" {
		t.Errorf("String = %q, want trimmed", q.String())
	}
}

// LIKE のメタ文字は文字そのものとして引けるよう、エスケープして前後を % で囲む。
func TestLikePattern(t *testing.T) {
	q, _ := search.NewQuery(`100%_\`)
	if got, want := q.LikePattern(), `%100\%\_\\%`; got != want {
		t.Errorf("LikePattern = %q, want %q", got, want)
	}
}

func TestExcerpt(t *testing.T) {
	q := func(s string) search.Query {
		v, err := search.NewQuery(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tests := []struct {
		name  string
		text  string
		query string
		width int
		want  string
	}{
		{"日本語の中ほど", "あいうえおかきくけこさしすせそ", "くけ", 2, "…かきくけこさ…"},
		{"先頭付近は前を切らない", "ログイン画面の修正を行う", "ログ", 3, "ログイン画…"},
		{"末尾付近は後ろを切らない", "あいうえおかきくけこ", "けこ", 3, "…かきくけこ"},
		{"全体が収まれば何も付けない", "短い文", "短", 40, "短い文"},
		{"一致なしは先頭から 2*width", "あいうえおかきくけこ", "ざ", 2, "あいうえ…"},
		{"一致なしで収まれば全体", "あい", "ざ", 2, "あい"},
		{"大文字小文字を区別しない", "Fix the LOGIN page now", "login", 4, "…the LOGIN pag…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := search.Excerpt(tt.text, q(tt.query), tt.width); got != tt.want {
				t.Errorf("Excerpt = %q, want %q", got, tt.want)
			}
		})
	}
}

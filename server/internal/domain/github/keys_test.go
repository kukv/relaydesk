package github_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestExtractKeys(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"two keys", []string{"Fix TM-42 and tm-7"}, []string{"TM-42", "TM-7"}},
		{"longer prefix", []string{"XTM-42"}, []string{"XTM-42"}},
		{"long number", []string{"TM-420"}, []string{"TM-420"}},
		{"leading zero", []string{"TM-042"}, []string{}},
		{"branch", []string{"feature/tm-42-fix"}, []string{"TM-42"}},
		{"dedupe", []string{"TM-42 TM-42"}, []string{"TM-42"}},
		{"one letter prefix", []string{"A-1"}, []string{}},
		{"multiple texts", []string{"TM-1", "OPS-2 TM-1"}, []string{"TM-1", "OPS-2"}},
		{"prefix too long", []string{"ABCDEFGHIJK-1"}, []string{}},
		{"punctuation around", []string{"(TM-5), [TM-6]."}, []string{"TM-5", "TM-6"}},
		{"none", []string{"nothing here", ""}, []string{}},
		{
			"at most ten",
			[]string{"TM-1 TM-2 TM-3 TM-4 TM-5", "TM-6 TM-7 TM-8 TM-9 TM-10 TM-11 TM-12"},
			[]string{"TM-1", "TM-2", "TM-3", "TM-4", "TM-5", "TM-6", "TM-7", "TM-8", "TM-9", "TM-10"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := github.ExtractKeys(tt.in...)
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i].String() != tt.want[i] {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestClassifyKeys(t *testing.T) {
	type kr struct {
		key  string
		kind github.LinkKind
	}
	c, r := github.LinkCloses, github.LinkRefs
	tests := []struct {
		name              string
		title, head, body string
		want              []kr
	}{
		{"title closes", "MDPJ-1 fix", "", "", []kr{{"MDPJ-1", c}}},
		{"body refs", "fix", "", "Refs MDPJ-2", []kr{{"MDPJ-2", r}}},
		{"colon and comma", "fix", "", "refs: MDPJ-2, MDPJ-3", []kr{{"MDPJ-2", r}, {"MDPJ-3", r}}},
		{"japanese comma", "fix", "", "Refs MDPJ-1、MDPJ-2", []kr{{"MDPJ-1", r}, {"MDPJ-2", r}}},
		{"related to and", "fix", "", "Related to MDPJ-2 and MDPJ-3", []kr{{"MDPJ-2", r}, {"MDPJ-3", c}}},
		{"other words", "fix", "", "RELATES TO MDPJ-6\nReferences MDPJ-7\npart of MDPJ-8", []kr{{"MDPJ-6", r}, {"MDPJ-7", r}, {"MDPJ-8", r}}},
		{"words with spaces and tab", "fix", "", "Related  to MDPJ-6\nrelates\tto MDPJ-7\nPart \t of MDPJ-8", []kr{{"MDPJ-6", r}, {"MDPJ-7", r}, {"MDPJ-8", r}}},
		{"words do not cross newline", "fix", "", "Related\nto MDPJ-6", []kr{{"MDPJ-6", c}}},
		{"closes wins", "MDPJ-2 fix", "", "Part of MDPJ-2", []kr{{"MDPJ-2", c}}},
		{"branch is closes", "fix", "mdpj-4-x", "Refs MDPJ-4", []kr{{"MDPJ-4", c}}},
		{"title refs", "Refs MDPJ-5 cleanup", "", "", []kr{{"MDPJ-5", r}}},
		{"newline ends ref list", "fix", "", "Refs MDPJ-1\nMDPJ-2", []kr{{"MDPJ-1", r}, {"MDPJ-2", c}}},
		{"comma newline ends ref list", "fix", "", "Refs MDPJ-1,\nMDPJ-2", []kr{{"MDPJ-1", r}, {"MDPJ-2", c}}},
		{"prefs is not a word", "fix", "", "Prefs MDPJ-1", []kr{{"MDPJ-1", c}}},
		{"code span", "fix", "", "Refs `MDPJ-20`", []kr{{"MDPJ-20", r}}},
		{"code span list", "fix", "", "Refs `MDPJ-1`, `MDPJ-2`", []kr{{"MDPJ-1", r}, {"MDPJ-2", r}}},
		{"markdown link", "fix", "", "Refs [MDPJ-20](https://example.com/MDPJ-20)", []kr{{"MDPJ-20", r}}},
		{"markdown link list", "fix", "", "Refs [MDPJ-1](https://example.com/a), [MDPJ-2]", []kr{{"MDPJ-1", r}, {"MDPJ-2", r}}},
		{"after code span list ends", "fix", "", "Refs `MDPJ-1` and MDPJ-2", []kr{{"MDPJ-1", r}, {"MDPJ-2", c}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := github.ClassifyKeys(tt.title, tt.head, tt.body)
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i].Key.String() != tt.want[i].key || got[i].Kind != tt.want[i].kind {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// 上限に達した後のキーは足さないが、すでに集めたキーが後ろで閉じるとして出れば閉じるに直す。
func TestClassifyKeys_MixedKindsAtLimit(t *testing.T) {
	refs := make([]string, github.MaxLinkedTasks)
	for i := range refs {
		refs[i] = fmt.Sprintf("MDPJ-%d", i+1)
	}
	body := "Refs " + strings.Join(refs, ", ") + "\nMDPJ-99 MDPJ-1"
	got := github.ClassifyKeys("fix", "", body)
	if len(got) != github.MaxLinkedTasks {
		t.Fatalf("len = %d, want %d: %v", len(got), github.MaxLinkedTasks, got)
	}
	for i, ref := range got {
		want := github.LinkRefs
		if i == 0 {
			want = github.LinkCloses
		}
		if ref.Key.String() != refs[i] || ref.Kind != want {
			t.Fatalf("got[%d] = %v, want {%s %s}", i, ref, refs[i], want)
		}
	}
}

func TestParseLinkKind(t *testing.T) {
	if k, err := github.ParseLinkKind(""); err != nil || k != github.LinkCloses {
		t.Fatalf("empty: %v %v", k, err)
	}
	if k, err := github.ParseLinkKind("refs"); err != nil || !k.IsRefs() {
		t.Fatalf("refs: %v %v", k, err)
	}
	if _, err := github.ParseLinkKind("x"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("x: %v", err)
	}
}

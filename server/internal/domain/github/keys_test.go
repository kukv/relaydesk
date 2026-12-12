package github_test

import (
	"testing"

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

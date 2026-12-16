package github_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestRightLines(t *testing.T) {
	tests := []struct {
		name  string
		patch string
		want  []int
	}{
		{
			"複数の hunk(足した行と文脈の行。削除した行は数えない)",
			"@@ -1,3 +1,4 @@ func a()\n ctx1\n-old\n+new1\n+new2\n ctx2\n@@ -20,3 +21,3 @@\n ctx3\n-x\n+y\n ctx4",
			[]int{1, 2, 3, 4, 21, 22, 23},
		},
		{"追加だけ(新しいファイル)", "@@ -0,0 +1,3 @@\n+a\n+b\n+c", []int{1, 2, 3}},
		{"削除だけ", "@@ -1,2 +0,0 @@\n-a\n-b", nil},
		{
			"No newline at end of file の印は行に数えない",
			"@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+c\n\\ No newline at end of file",
			[]int{1, 2},
		},
		{"行数を省いた hunk(1 行)", "@@ -1 +1 @@\n-a\n+b", []int{1}},
		{"末尾の改行", "@@ -1 +1 @@\n-a\n+b\n", []int{1}},
		{"空", "", nil},
		{"hunk の前に行がある", "garbage\n@@ -1 +1 @@\n+a", nil},
		{"壊れたヘッダ", "@@ -x +y @@\n+a", nil},
		{"hunk の中の知らない行", "@@ -1,2 +1,2 @@\n a\nzzz", nil},
		{"hunk の中の空行", "@@ -1,2 +1,2 @@\n a\n\n", nil},
		{"hunk が終わった後の知らない行", "@@ -1 +1 @@\n+a\nzzz", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := github.RightLines(tt.patch)
			if got == nil {
				t.Fatal("RightLines は nil を返さない")
			}
			gotLines := slices.Sorted(maps.Keys(got))
			if len(gotLines) == 0 && len(tt.want) == 0 {
				return
			}
			if !slices.Equal(gotLines, tt.want) {
				t.Errorf("lines = %v, want %v", gotLines, tt.want)
			}
		})
	}
}

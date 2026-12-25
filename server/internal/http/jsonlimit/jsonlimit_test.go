package jsonlimit_test

import (
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/http/jsonlimit"
)

func TestTooManyValues(t *testing.T) {
	array := func(elem string, n int) string {
		return `{"ids":[` + strings.TrimSuffix(strings.Repeat(elem+",", n), ",") + `]}`
	}
	// 配列の要素 n 個は、外側の { と [ と、要素の間の , で n+1 と数える。
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"空の本文":              {"", false},
		"上限ちょうど":            {array("0", jsonlimit.MaxValues-1), false},
		"上限を 1 つ超える":        {array("0", jsonlimit.MaxValues), true},
		"空のオブジェクトの配列":       {array("{}", jsonlimit.MaxValues), true},
		"入れ子の配列":            {strings.Repeat("[", jsonlimit.MaxValues+1), true},
		"文字列の中の記号は数えない":     {`{"body":"` + strings.Repeat(",[{", jsonlimit.MaxValues) + `"}`, false},
		"エスケープした引用符は終わりでない": {`{"body":"\"` + strings.Repeat(",", jsonlimit.MaxValues+1) + `"}`, false},
		"エスケープした \\ の後の引用符で文字列が終わる": {`["\\",` + strings.Repeat("0,", jsonlimit.MaxValues) + `0]`, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := jsonlimit.TooManyValues([]byte(tc.body), jsonlimit.MaxValues); got != tc.want {
				t.Errorf("TooManyValues = %v, want %v", got, tc.want)
			}
		})
	}
}

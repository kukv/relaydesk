package appgithub

// HandledEvents は Webhook で受けて取り込むイベント(X-GitHub-Event)。ここに無いもの(ping を含む)は保存しない。
// ポーリングの観測を書く内部のイベント名 poll は Webhook のイベントではないので入れない。installation_repositories は
// 受けない(リポジトリはインストールから読み直す)。
var HandledEvents = []string{
	"pull_request",
	"pull_request_review",
	"check_suite",
	"status",
	"installation",
}

// IsHandledEvent は name が Webhook で受けるイベントかを返す。
func IsHandledEvent(name string) bool {
	for _, e := range HandledEvents {
		if e == name {
			return true
		}
	}
	return false
}

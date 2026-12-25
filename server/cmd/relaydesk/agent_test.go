package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
	"github.com/kukv/relaydesk/server/internal/infra/sandbox"
)

// agentRunsEnabled は、WIF の設定(ルール ID と組織 ID)が無ければ false を返し、あるのにトークンのファイルのパスが
// 無ければ ANTHROPIC_IDENTITY_TOKEN_FILE を名指しするエラーを返す。
func TestAgentRunsEnabled(t *testing.T) {
	full := config.AnthropicConfig{
		FederationRuleID: "fdrl_example", OrganizationID: "org-example", IdentityTokenFile: "/var/run/example/token",
	}
	t.Run("disabled", func(t *testing.T) {
		if ok, err := agentRunsEnabled(config.AnthropicConfig{}); ok || err != nil {
			t.Errorf("agentRunsEnabled = %v, %v, want false, nil", ok, err)
		}
	})
	t.Run("enabled", func(t *testing.T) {
		if ok, err := agentRunsEnabled(full); !ok || err != nil {
			t.Errorf("agentRunsEnabled = %v, %v, want true, nil", ok, err)
		}
	})
	t.Run("no token file", func(t *testing.T) {
		cfg := full
		cfg.IdentityTokenFile = ""
		ok, err := agentRunsEnabled(cfg)
		if ok || err == nil || !strings.Contains(err.Error(), "ANTHROPIC_IDENTITY_TOKEN_FILE") {
			t.Errorf("agentRunsEnabled = %v, %v, want an error naming ANTHROPIC_IDENTITY_TOKEN_FILE", ok, err)
		}
	})
}

// WIF の設定が無ければ、agent は何もしないまま動かず、起動に失敗する。
func TestNewAgent_RequiresFederation(t *testing.T) {
	_, err := newAgent(nil, &apptest.Recorder{}, nil, testGitHub(t), config.AnthropicConfig{}, nil)
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_FEDERATION_RULE_ID") {
		t.Errorf("err = %v, want an error naming ANTHROPIC_FEDERATION_RULE_ID", err)
	}
}

// testAnthropic はエージェントの run を進める WIF の設定(作るだけで、トークンのファイルは読まない)。
var testAnthropic = config.AnthropicConfig{
	FederationRuleID: "fdrl_example", OrganizationID: "org-example", IdentityTokenFile: "/var/run/example/token",
}

func toolNames(a *agent) []string {
	var names []string
	for _, s := range a.tools.Specs() {
		names = append(names, s.Name)
	}
	return names
}

// SANDBOX_NAMESPACE が無ければ、エージェントの道具はタスクとコメントの 5 つだけで、作業場所の掃除もしない。
func TestAgent_SandboxDisabledWithoutNamespace(t *testing.T) {
	a, err := newAgent(nil, &apptest.Recorder{}, nil, testGitHub(t), testAnthropic, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(a); len(got) != 5 {
		t.Errorf("tools = %v, want the 5 task and comment tools", got)
	}
	if a.sweeper != nil {
		t.Error("sweeper is wired without a sandbox")
	}
}

// 作業場所があれば、コードの道具(clone・push・PR の作成など)を渡し、作業場所の掃除も配線する。
func TestAgent_SandboxEnabled(t *testing.T) {
	sb := &workerSandbox{
		Sandbox: sandbox.New(fake.NewClientset(), &rest.Config{}, "relaydesk-sandbox", "registry.example/sandbox:1"), DefaultImage: "registry.example/sandbox:1",
		MaxPods: 3,
	}
	a, err := newAgent(nil, &apptest.Recorder{}, nil, testGitHub(t), testAnthropic, sb)
	if err != nil {
		t.Fatal(err)
	}
	got := toolNames(a)
	for _, name := range []string{"clone_repository", "push_branch", "create_pull_request"} {
		if !slices.Contains(got, name) {
			t.Errorf("tools = %v, want %s", got, name)
		}
	}
	if a.sweeper == nil {
		t.Error("sweeper is not wired with a sandbox")
	}
}

// 作業場所の道具は GitHub の App で clone・push するので、GitHub 連携が無いのに作業場所があれば起動を止める。
func TestAgent_SandboxRequiresGitHub(t *testing.T) {
	sb := &workerSandbox{Sandbox: sandbox.New(fake.NewClientset(), &rest.Config{}, "relaydesk-sandbox", "registry.example/sandbox:1"), DefaultImage: "x", MaxPods: 3}
	_, err := newAgent(nil, &apptest.Recorder{}, nil, nil, testAnthropic, sb)
	if err == nil || !strings.Contains(err.Error(), "SANDBOX_NAMESPACE") {
		t.Errorf("err = %v, want an error naming SANDBOX_NAMESPACE", err)
	}
}

// recordingWatcher は見回りの呼び出しを、呼ばれた順に残す。
type recordingWatcher struct{ calls []string }

func (r *recordingWatcher) WatchCI(context.Context)    { r.calls = append(r.calls, "ci") }
func (r *recordingWatcher) WatchFlows(context.Context) { r.calls = append(r.calls, "flows") }

// run のループは、リーダーになった最初の回に CI 待ちの run・レビューの流れの順に見回り、30 秒たつまではまた見回らない。
func TestAgent_TickWatches(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	a, err := newAgent(dbtest.New(t), &apptest.Recorder{}, nil, testGitHub(t), testAnthropic, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.watcher == nil {
		t.Fatal("watcher is not wired")
	}
	rec := &recordingWatcher{}
	a.watcher = rec
	tick := a.tick()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick(ctx)
	tick(ctx)
	if want := []string{"ci", "flows"}; !slices.Equal(rec.calls, want) {
		t.Errorf("calls = %v, want %v", rec.calls, want)
	}
	next, cancelNext := context.WithCancel(context.Background())
	defer cancelNext()
	tick(next)
	if want := []string{"ci", "flows", "ci", "flows"}; !slices.Equal(rec.calls, want) {
		t.Errorf("after a new lease: calls = %v, want %v", rec.calls, want)
	}
}

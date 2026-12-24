//go:build kind

// kind のクラスタで pods/exec を通して確かめる。KUBECONFIG のクラスタに SANDBOX_TEST_NAMESPACE(既定は relaydesk-sandbox-test)を作っておく。
// イメージは SANDBOX_TEST_IMAGE(既定は coreutils の timeout と git がある buildpack-deps:bookworm-scm)。
//
//	go test -tags kind ./internal/infra/sandbox/
package sandbox

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

const defaultKindImage = "buildpack-deps:bookworm-scm"

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func newKindSandbox(t *testing.T) *K8s {
	t.Helper()
	cfg, err := clientcmd.BuildConfigFromFlags("", os.Getenv("KUBECONFIG"))
	if err != nil {
		t.Fatalf("kubeconfig: %v", err)
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return New(client, cfg, envOr("SANDBOX_TEST_NAMESPACE", "relaydesk-sandbox-test"), envOr("SANDBOX_TEST_IMAGE", defaultKindImage))
}

// processLines はコンテナの中のプロセスのコマンドラインを 1 行ずつ返すコマンド。
var processLines = []string{"sh", "-c", `for p in /proc/[0-9]*; do tr '\0' ' ' < "$p/cmdline"; echo; done`}

func TestKind_EnsureExecRemove(t *testing.T) {
	s := newKindSandbox(t)
	ctx := context.Background()
	id := agentrun.NewID()
	t.Cleanup(func() { _ = s.Remove(context.Background(), id) })

	if err := s.Ensure(ctx, id, envOr("SANDBOX_TEST_IMAGE", defaultKindImage)); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	res, err := s.Exec(ctx, id, appagentrun.ExecCommand{
		Args:    []string{"sh", "-c", `cat; echo oops >&2; exit 3`},
		Stdin:   []byte("hello\nworld"),
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if got := string(res.Stdout); got != "hello\nworld" {
		t.Errorf("stdout = %q", got)
	}
	if got := string(res.Stderr); got != "oops\n" {
		t.Errorf("stderr = %q", got)
	}
	if res.ExitCode != 3 || res.TimedOut {
		t.Errorf("exit = %d, timedOut = %v", res.ExitCode, res.TimedOut)
	}

	// 秘密は取得用のコンテナの環境変数にだけあり、動いている間のどのプロセスの引数にも無い。
	const secret = "s3cret-token-value"
	res, err = s.Fetch(ctx, id, appagentrun.FetchCommand{
		Args: []string{"printenv", "GIT_TOKEN"}, Secrets: map[string]string{"GIT_TOKEN": secret, "OTHER": "x"}, Timeout: 30 * time.Second,
	})
	if err != nil || string(res.Stdout) != secret+"\n" {
		t.Fatalf("Fetch: %v, exit %d, stderr %q", err, res.ExitCode, res.Stderr)
	}
	res, err = s.Fetch(ctx, id, appagentrun.FetchCommand{
		Args: processLines, Secrets: map[string]string{"GIT_TOKEN": secret}, Timeout: 30 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("list processes: %v, exit %d, stderr %q", err, res.ExitCode, res.Stderr)
	}
	if strings.Contains(string(res.Stdout), secret) {
		t.Errorf("secret found in a process command line:\n%s", res.Stdout)
	}
	if !strings.Contains(string(res.Stdout), "timeout -k") {
		t.Errorf("own process not listed:\n%s", res.Stdout)
	}

	// 時間切れでコンテナの中のプロセスも消える(TERM を無視する子も -k で消える)。
	start := time.Now()
	res, err = s.Exec(ctx, id, appagentrun.ExecCommand{
		Args:    []string{"sh", "-c", `trap '' TERM; sleep 300; :`},
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Exec timeout: %v", err)
	}
	if !res.TimedOut {
		t.Errorf("timedOut = false, exit = %d", res.ExitCode)
	}
	t.Logf("timeout returned after %s with exit %d", time.Since(start), res.ExitCode)
	assertNoProcess(t, s, id, "sleep 300")

	// 取り消し: 手元の待ちは ctx ですぐ止まる。コンテナの中のプロセスは止まらず、Timeout(と -k の猶予)で消える。
	cancelCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_, err = s.Exec(cancelCtx, id, appagentrun.ExecCommand{
		Args: []string{"sleep", "301"}, Timeout: 10 * time.Second,
	})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("canceled Exec: err = %v, want DeadlineExceeded", err)
	}
	if lines := processesMatching(t, s, id, "sleep 301"); len(lines) > 0 {
		t.Logf("取り消しの直後に残るプロセス: %q", lines)
	}
	time.Sleep(10 * time.Second)
	assertNoProcess(t, s, id, "sleep 301")

	if err := s.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := s.Exec(ctx, id, appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second}); !errors.Is(err, appagentrun.ErrNoSandbox) {
		t.Errorf("Exec after Remove: err = %v, want ErrNoSandbox", err)
	}
}

// kindFixture は作業場所を立て、それぞれのコンテナで sh の文を動かす。
func kindFixture(t *testing.T) (s *K8s, id agentrun.ID, agent func(script string) appagentrun.ExecResult, fetcher func(script string) appagentrun.ExecResult) {
	t.Helper()
	s, id = newKindSandbox(t), agentrun.NewID()
	ctx := context.Background()
	t.Cleanup(func() { _ = s.Remove(context.Background(), id) })
	if err := s.Ensure(ctx, id, envOr("SANDBOX_TEST_IMAGE", defaultKindImage)); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	agent = func(script string) appagentrun.ExecResult {
		t.Helper()
		res, err := s.Exec(ctx, id, appagentrun.ExecCommand{Args: []string{"sh", "-c", script}, Timeout: time.Minute})
		if err != nil {
			t.Fatalf("Exec: %v", err)
		}
		return res
	}
	fetcher = func(script string) appagentrun.ExecResult {
		t.Helper()
		res, err := s.Fetch(ctx, id, appagentrun.FetchCommand{
			Args: []string{"sh", "-c", script}, Secrets: map[string]string{"GIT_TOKEN": "dummy-token"}, Timeout: time.Minute,
		})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		return res
	}
	return s, id, agent, fetcher
}

// エージェントのコンテナから、取得用のコンテナのプロセス・環境変数・ファイルに届かない。取ったリポジトリは読めて clone でき、
// 書けず、取得のロックも見えない。取得用のコンテナからは /workspace が見えず、ルートのファイルシステムに書けない。
// /dev/shm とネットワークは Pod の中で共有なので、秘密や、取得用のコンテナが信じる入力を置かない。
func TestKind_FetcherIsUnreachableFromAgent(t *testing.T) {
	_, _, agent, fetcher := kindFixture(t)

	if res := fetcher(`cd /fetched && git init -q --bare -b main r.git && git -C r.git -c user.name=a -c user.email=a@example.invalid \
  commit-tree -m x "$(git -C r.git hash-object -w -t tree /dev/null)" >sha && git -C r.git update-ref refs/heads/main "$(cat sha)"
sleep 20 >/dev/null 2>&1 &`); res.ExitCode != 0 {
		t.Fatalf("prepare: exit %d, %s", res.ExitCode, res.Stderr)
	}
	if res := fetcher(`cat /proc/[0-9]*/environ | tr '\0' '\n' | grep -c '^GIT_TOKEN='`); res.ExitCode != 0 {
		t.Fatalf("取得用のコンテナの中でも環境変数を読めない(確かめ方が違う): %s", res.Stderr)
	}
	if res := agent(`cat /proc/[0-9]*/environ 2>/dev/null | tr '\0' '\n' | grep -c '^GIT_TOKEN='`); res.ExitCode != 1 {
		t.Errorf("エージェントのコンテナから取得用のコンテナの環境変数が見えた: %s", res.Stdout)
	}
	if res := agent(`grep -rlE 'GIT_TOKEN|dummy-token' /fetched /tmp /dev/shm /var/tmp 2>/dev/null`); len(res.Stdout) != 0 {
		t.Errorf("トークンがファイルに残っている: %s", res.Stdout)
	}
	if res := agent(`touch /fetched/x || touch /fetched/r.git/config`); res.ExitCode == 0 {
		t.Error("エージェントのコンテナから /fetched に書けた")
	}
	if res := fetcher(`touch /fetch-lock/x`); res.ExitCode != 0 {
		t.Errorf("取得用のコンテナが /fetch-lock に書けない: %s", res.Stderr)
	}
	if res := agent(`test ! -e /fetch-lock`); res.ExitCode != 0 {
		t.Error("エージェントのコンテナから取得のロックが見える")
	}
	if res := agent(`git clone -q /fetched/r.git /workspace/r && git -C /workspace/r log --oneline`); res.ExitCode != 0 {
		t.Errorf("写しから clone できない: %s", res.Stderr)
	}
	if res := fetcher(`test ! -e /workspace/r && ! touch /tmp/x 2>/dev/null && ! touch /root/x 2>/dev/null`); res.ExitCode != 0 {
		t.Errorf("取得用のコンテナから /workspace が見えるか、ルートのファイルシステムに書ける")
	}
}

// 取得用のコンテナがメモリの上限で止まったら、エージェントのコンテナが動いていても、次の操作で作業場所が消えたものになり、
// 立て直せる。
func TestKind_FetcherOutOfMemory(t *testing.T) {
	s, id, _, _ := kindFixture(t)
	ctx := context.Background()

	res, err := s.Fetch(ctx, id, appagentrun.FetchCommand{Args: []string{"sh", "-c", `head -c 3000000000 /dev/zero | tail | wc -c`}, Timeout: time.Minute})
	t.Logf("over the limit: exit = %d, err = %v", res.ExitCode, err)

	deadline := time.Now().Add(30 * time.Second)
	for !errors.Is(err, appagentrun.ErrSandboxGone) && time.Now().Before(deadline) {
		time.Sleep(time.Second)
		_, err = s.Exec(ctx, id, appagentrun.ExecCommand{Args: []string{"true"}, Timeout: 10 * time.Second})
	}
	if !errors.Is(err, appagentrun.ErrSandboxGone) {
		t.Fatalf("err = %v, want ErrSandboxGone", err)
	}
	if err := s.Ensure(ctx, id, envOr("SANDBOX_TEST_IMAGE", defaultKindImage)); err != nil {
		t.Fatalf("Ensure again: %v", err)
	}
	if res, err := s.Fetch(ctx, id, appagentrun.FetchCommand{Args: []string{"true"}, Timeout: 10 * time.Second}); err != nil || res.ExitCode != 0 {
		t.Errorf("Fetch after recreation: %+v, %v", res, err)
	}
}

func TestKind_MissingImageIsStartError(t *testing.T) {
	s := newKindSandbox(t)
	id := agentrun.NewID()
	t.Cleanup(func() { _ = s.Remove(context.Background(), id) })

	err := s.Ensure(context.Background(), id, "relaydesk.invalid/no-such-image:0")

	var startErr *appagentrun.SandboxStartError
	if !errors.As(err, &startErr) {
		t.Fatalf("err = %v, want SandboxStartError", err)
	}
	t.Logf("reason: %s", startErr.Reason)
	ids, err := s.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, got := range ids {
		if got == id {
			t.Error("failed pod is left behind")
		}
	}
}

func processesMatching(t *testing.T, s *K8s, id agentrun.ID, needle string) []string {
	t.Helper()
	res, err := s.Exec(context.Background(), id, appagentrun.ExecCommand{Args: processLines, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("list processes: %v", err)
	}
	var found []string
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		if strings.Contains(line, needle) {
			found = append(found, line)
		}
	}
	return found
}

func assertNoProcess(t *testing.T, s *K8s, id agentrun.ID, needle string) {
	t.Helper()
	if lines := processesMatching(t, s, id, needle); len(lines) > 0 {
		t.Errorf("process %q still running: %q", needle, lines)
	}
}

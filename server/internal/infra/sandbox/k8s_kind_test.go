//go:build kind

// kind のクラスタで pods/exec を通して確かめる。KUBECONFIG のクラスタに SANDBOX_TEST_NAMESPACE(既定は relaydesk-sandbox-test)を作っておく。
// イメージは SANDBOX_TEST_IMAGE(既定は coreutils の timeout がある debian:bookworm-slim)。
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
	return New(client, cfg, envOr("SANDBOX_TEST_NAMESPACE", "relaydesk-sandbox-test"))
}

// processLines はコンテナの中のプロセスのコマンドラインを 1 行ずつ返すコマンド。
var processLines = []string{"sh", "-c", `for p in /proc/[0-9]*; do tr '\0' ' ' < "$p/cmdline"; echo; done`}

func TestKind_EnsureExecRemove(t *testing.T) {
	s := newKindSandbox(t)
	ctx := context.Background()
	id := agentrun.NewID()
	t.Cleanup(func() { _ = s.Remove(context.Background(), id) })

	if err := s.Ensure(ctx, id, envOr("SANDBOX_TEST_IMAGE", "debian:bookworm-slim")); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	const secret = "s3cret-token-value"
	res, err := s.Exec(ctx, id, appagentrun.ExecCommand{
		Args:    []string{"sh", "-c", `printenv GIT_TOKEN; cat; echo oops >&2; exit 3`},
		Secrets: map[string]string{"GIT_TOKEN": secret, "OTHER": "x"},
		Stdin:   []byte("hello\nworld"),
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if got := string(res.Stdout); got != secret+"\nhello\nworld" {
		t.Errorf("stdout = %q", got)
	}
	if got := string(res.Stderr); got != "oops\n" {
		t.Errorf("stderr = %q", got)
	}
	if res.ExitCode != 3 || res.TimedOut {
		t.Errorf("exit = %d, timedOut = %v", res.ExitCode, res.TimedOut)
	}

	// 動いている間のどのプロセスの引数にも秘密が無い。
	res, err = s.Exec(ctx, id, appagentrun.ExecCommand{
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

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

const testNamespace = "sandbox"

// newTestSandbox は作った Pod がすぐ Running になる fake の client で組む。
func newTestSandbox(t *testing.T, objects ...runtime.Object) (*K8s, *fake.Clientset) {
	t.Helper()
	client := fake.NewClientset(objects...)
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		pod.Status.Phase = corev1.PodRunning
		return false, nil, nil
	})
	s := New(client, nil, testNamespace)
	s.pollInterval = time.Millisecond
	return s, client
}

func TestEnsure_CreatesPodWithLabelsAndHardening(t *testing.T) {
	s, client := newTestSandbox(t)
	id := agentrun.NewID()

	if err := s.Ensure(context.Background(), id, "example/sandbox:1"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	pod, err := client.CoreV1().Pods(testNamespace).Get(context.Background(), "relaydesk-sandbox-"+id.String(), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get pod: %v", err)
	}
	if pod.Labels["app.kubernetes.io/managed-by"] != "relaydesk" || pod.Labels["relaydesk.dev/run"] != id.String() {
		t.Errorf("labels = %v", pod.Labels)
	}
	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Errorf("automountServiceAccountToken = %v, want false", pod.Spec.AutomountServiceAccountToken)
	}
	if pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Errorf("restartPolicy = %q", pod.Spec.RestartPolicy)
	}
	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("containers = %d", len(pod.Spec.Containers))
	}
	c := pod.Spec.Containers[0]
	if c.Image != "example/sandbox:1" {
		t.Errorf("image = %q", c.Image)
	}
	if c.WorkingDir != "/workspace" {
		t.Errorf("workingDir = %q", c.WorkingDir)
	}
	sc := c.SecurityContext
	if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Errorf("allowPrivilegeEscalation must be false: %+v", sc)
	}
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.RunAsUser == nil || *sc.RunAsUser == 0 {
		t.Errorf("must run as non-root: %+v", sc)
	}
	if sc == nil || sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("capabilities must drop ALL: %+v", sc)
	}
	if c.Resources.Limits.Cpu().String() != "2" || c.Resources.Limits.Memory().String() != "4Gi" {
		t.Errorf("limits = %v", c.Resources.Limits)
	}
	if got := c.Resources.Requests.StorageEphemeral().String(); got != "1Gi" {
		t.Errorf("ephemeral-storage request = %s, want 1Gi", got)
	}
	if got := c.Resources.Limits.StorageEphemeral().String(); got != "10Gi" {
		t.Errorf("ephemeral-storage limit = %s, want 10Gi", got)
	}
	if len(pod.Spec.Volumes) != 1 || pod.Spec.Volumes[0].EmptyDir == nil || pod.Spec.Volumes[0].EmptyDir.SizeLimit == nil ||
		pod.Spec.Volumes[0].EmptyDir.SizeLimit.String() != "10Gi" {
		t.Errorf("workspace volume must be an emptyDir limited to 10Gi: %+v", pod.Spec.Volumes)
	}
	// run の 2 時間の上限より後に、クラスタの側でも止める。
	if d := pod.Spec.ActiveDeadlineSeconds; d == nil || *d != int64((150*time.Minute).Seconds()) {
		t.Errorf("activeDeadlineSeconds = %v, want 9000", d)
	}
}

// クラスタが Pod を作るのを拒んだら(権限・ポリシー・不正な spec)、呼び直しても変わらないので、生のエラーを出さない
// 理由の *SandboxStartError にする。
func TestEnsure_CreateRejectedIsStartError(t *testing.T) {
	gr := corev1.Resource("pods")
	tests := []struct {
		name   string
		err    error
		reason string
	}{
		{"forbidden", apierrors.NewForbidden(gr, "x", errors.New("violates PodSecurity on apiserver.internal")), "拒んだ"},
		{"invalid", apierrors.NewInvalid(corev1.SchemeGroupVersion.WithKind("Pod").GroupKind(), "x", nil), "受け付けなかった"},
		{"unauthorized", apierrors.NewUnauthorized("token expired"), "拒んだ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientset()
			client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, tt.err
			})
			s := New(client, nil, testNamespace)

			err := s.Ensure(context.Background(), agentrun.NewID(), "example/sandbox:1")

			var startErr *appagentrun.SandboxStartError
			if !errors.As(err, &startErr) {
				t.Fatalf("err = %v, want SandboxStartError", err)
			}
			if !strings.Contains(startErr.Reason, tt.reason) || strings.Contains(startErr.Reason, "apiserver") {
				t.Errorf("reason = %q, want it to contain %q and no raw cluster text", startErr.Reason, tt.reason)
			}
		})
	}
}

// 割り当て(ResourceQuota)の超過は、ほかの run の Pod が消えれば空くので、呼び直せる ErrSandboxUnavailable にする。
// 呼び直しを使い切ったときに見せる理由(*SandboxStartError)も持つ。
func TestEnsureFailure_QuotaIsUnavailable(t *testing.T) {
	client := fake.NewClientset()
	client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(corev1.Resource("pods"), "x", errors.New("exceeded quota: compute, requested: cpu=2"))
	})
	s := New(client, nil, testNamespace)

	err := s.Ensure(context.Background(), agentrun.NewID(), "example/sandbox:1")

	if !errors.Is(err, appagentrun.ErrSandboxUnavailable) {
		t.Fatalf("err = %v, want ErrSandboxUnavailable", err)
	}
	var startErr *appagentrun.SandboxStartError
	if !errors.As(err, &startErr) || !strings.Contains(startErr.Reason, "割り当て") || strings.Contains(startErr.Reason, "cpu") {
		t.Errorf("err = %v, want a SandboxStartError with the quota reason and no raw cluster text", err)
	}
}

// そのほかの API の失敗は、呼び直せば通りうる ErrSandboxUnavailable にする(Executor が間を空けて呼び直し、尽きたら
// is_error にする)。
func TestEnsure_OtherAPIFailureIsUnavailable(t *testing.T) {
	client := fake.NewClientset()
	client.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("etcd")
	})
	s := New(client, nil, testNamespace)

	err := s.Ensure(context.Background(), agentrun.NewID(), "example/sandbox:1")

	if !errors.Is(err, appagentrun.ErrSandboxUnavailable) {
		t.Fatalf("err = %v, want ErrSandboxUnavailable", err)
	}
}

// このプロセスが立てた Pod が消えていたら、黙って作り直さずに ErrSandboxGone を返す(消えた回数を数え、エージェントに
// 知らせる)。次の Ensure は作り直す。
func TestEnsure_StartedPodVanishedIsGone(t *testing.T) {
	for _, terminate := range []bool{false, true} {
		t.Run(fmt.Sprintf("terminated=%v", terminate), func(t *testing.T) {
			s, client := newTestSandbox(t)
			id := agentrun.NewID()
			ctx := context.Background()
			if err := s.Ensure(ctx, id, "example/sandbox:1"); err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			pods := client.CoreV1().Pods(testNamespace)
			if terminate {
				pod, err := pods.Get(ctx, podName(id), metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				pod.Status.Phase = corev1.PodFailed
				if _, err := pods.UpdateStatus(ctx, pod, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			} else if err := pods.Delete(ctx, podName(id), metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}

			if err := s.Ensure(ctx, id, "example/sandbox:1"); !errors.Is(err, appagentrun.ErrSandboxGone) {
				t.Fatalf("Ensure after vanish: err = %v, want ErrSandboxGone", err)
			}
			if err := s.Ensure(ctx, id, "example/sandbox:1"); err != nil {
				t.Fatalf("Ensure again: %v, want recreated", err)
			}
		})
	}
}

func TestEnsure_ExistingPodIsReused(t *testing.T) {
	id := agentrun.NewID()
	existing := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: podName(id), Namespace: testNamespace, UID: "original"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	s, client := newTestSandbox(t, existing)

	if err := s.Ensure(context.Background(), id, "example/sandbox:1"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	for _, a := range client.Actions() {
		if a.Matches("create", "pods") || a.Matches("delete", "pods") {
			t.Errorf("unexpected %s on pods", a.GetVerb())
		}
	}
}

func TestEnsure_ImagePullFailureIsStartError(t *testing.T) {
	client := fake.NewClientset()
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		pod.Status.Phase = corev1.PodPending
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name:  containerName,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "not found"}},
		}}
		return false, nil, nil
	})
	s := New(client, nil, testNamespace)
	s.pollInterval = time.Millisecond

	err := s.Ensure(context.Background(), agentrun.NewID(), "example/missing:1")

	var startErr *appagentrun.SandboxStartError
	if !errors.As(err, &startErr) {
		t.Fatalf("err = %v, want SandboxStartError", err)
	}
	if !strings.Contains(startErr.Reason, "ImagePullBackOff") {
		t.Errorf("reason = %q", startErr.Reason)
	}
}

func TestExec_MissingPod(t *testing.T) {
	s, client := newTestSandbox(t)
	id := agentrun.NewID()
	cmd := appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second}

	if _, err := s.Exec(context.Background(), id, cmd); !errors.Is(err, appagentrun.ErrNoSandbox) {
		t.Fatalf("before Ensure: err = %v, want ErrNoSandbox", err)
	}

	if err := s.Ensure(context.Background(), id, "example/sandbox:1"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := client.CoreV1().Pods(testNamespace).Delete(context.Background(), podName(id), metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.Exec(context.Background(), id, cmd); !errors.Is(err, appagentrun.ErrSandboxGone) {
		t.Fatalf("after vanish: err = %v, want ErrSandboxGone", err)
	}
	// 同じ消失を 2 回数えない。
	if _, err := s.Exec(context.Background(), id, cmd); !errors.Is(err, appagentrun.ErrNoSandbox) {
		t.Fatalf("second time: err = %v, want ErrNoSandbox", err)
	}
}

// Pod を読むのをクラスタが拒んだら(権限の不足)、ErrSandboxDenied にする(Executor が is_error にする)。
func TestExec_ForbiddenIsDenied(t *testing.T) {
	for _, apiErr := range []error{
		apierrors.NewForbidden(corev1.Resource("pods"), "x", errors.New("rbac")),
		apierrors.NewUnauthorized("token expired"),
	} {
		client := fake.NewClientset()
		client.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apiErr
		})
		s := New(client, nil, testNamespace)

		_, err := s.Exec(context.Background(), agentrun.NewID(), appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second})

		if !errors.Is(err, appagentrun.ErrSandboxDenied) {
			t.Errorf("err = %v, want ErrSandboxDenied", err)
		}
	}
}

// Pod を読むのが一時的に失敗したら ErrSandboxUnavailable。
func TestExec_GetFailureIsUnavailable(t *testing.T) {
	client := fake.NewClientset()
	client.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("etcd")
	})
	s := New(client, nil, testNamespace)

	_, err := s.Exec(context.Background(), agentrun.NewID(), appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second})

	if !errors.Is(err, appagentrun.ErrSandboxUnavailable) {
		t.Fatalf("err = %v, want ErrSandboxUnavailable", err)
	}
}

// exec の流れが途中で切れたら、コマンドが動いたかわからないので呼び直さない ErrSandboxInterrupted にする。拒まれた
// ときは ErrSandboxDenied。
func TestStreamFailure(t *testing.T) {
	if err := streamFailure(errors.New("websocket: close 1006")); !errors.Is(err, appagentrun.ErrSandboxInterrupted) {
		t.Errorf("broken stream: err = %v, want ErrSandboxInterrupted", err)
	}
	if err := streamFailure(apierrors.NewForbidden(corev1.Resource("pods"), "x", errors.New("rbac"))); !errors.Is(err, appagentrun.ErrSandboxDenied) {
		t.Errorf("forbidden: err = %v, want ErrSandboxDenied", err)
	}
}

func TestRemove_MissingIsNoop(t *testing.T) {
	s, _ := newTestSandbox(t)

	if err := s.Remove(context.Background(), agentrun.NewID()); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

func TestRemove_DeletesPod(t *testing.T) {
	s, client := newTestSandbox(t)
	id := agentrun.NewID()
	if err := s.Ensure(context.Background(), id, "example/sandbox:1"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if err := s.Remove(context.Background(), id); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	_, err := client.CoreV1().Pods(testNamespace).Get(context.Background(), podName(id), metav1.GetOptions{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("get after remove: err = %v, want NotFound", err)
	}
}

func TestList_OnlyManagedPods(t *testing.T) {
	unmanaged := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "other", Namespace: testNamespace,
		Labels: map[string]string{"relaydesk.dev/run": agentrun.NewID().String()},
	}}
	s, _ := newTestSandbox(t, unmanaged)
	id := agentrun.NewID()
	if err := s.Ensure(context.Background(), id, "example/sandbox:1"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	ids, err := s.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ids) != 1 || ids[0] != id {
		t.Fatalf("ids = %v, want [%s]", ids, id)
	}
}

func TestExecArgs_NeverContainSecrets(t *testing.T) {
	cmd := appagentrun.ExecCommand{
		Args:    []string{"git", "clone", "https://example.invalid/repo.git"},
		Secrets: map[string]string{"GIT_TOKEN": "ghs_secretvalue", "GIT_HEADER": "Authorization: basic c2VjcmV0"},
		Timeout: 90 * time.Second,
	}

	args := execArgs(cmd)

	if len(args) < 4 || args[0] != "timeout" || args[1] != "-k" {
		t.Fatalf("args must start with timeout -k: %q", args)
	}
	if args[3] != "90" {
		t.Errorf("timeout seconds = %q, want 90", args[3])
	}
	for _, a := range args {
		for _, v := range cmd.Secrets {
			if strings.Contains(a, v) {
				t.Errorf("arg %q contains a secret", a)
			}
		}
	}
	if tail := args[len(args)-3:]; strings.Join(tail, " ") != strings.Join(cmd.Args, " ") {
		t.Errorf("args must end with the command: %q", args)
	}
}

func TestExecStdin_SecretsThenBlankThenStdin(t *testing.T) {
	cmd := appagentrun.ExecCommand{
		Args:    []string{"cat"},
		Secrets: map[string]string{"B": "two", "A": "one"},
		Stdin:   []byte("body\nmore"),
	}

	got := execStdin(cmd)

	want := "A=one\nB=two\n\nbody\nmore"
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("stdin = %q, want %q", got, want)
	}

	if got := execStdin(appagentrun.ExecCommand{Stdin: []byte("x")}); string(got) != "\nx" {
		t.Errorf("no secrets: stdin = %q, want %q", got, "\nx")
	}
}

func TestValidateCommand_RejectsUnsafeSecrets(t *testing.T) {
	base := appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second}
	cases := map[string]map[string]string{
		"newline in value": {"TOKEN": "a\nb"},
		"bad name":         {"A=B": "x"},
		"empty name":       {"": "x"},
	}
	for name, secrets := range cases {
		t.Run(name, func(t *testing.T) {
			cmd := base
			cmd.Secrets = secrets
			if err := validateCommand(cmd); err == nil {
				t.Fatal("want error")
			}
		})
	}
	if err := validateCommand(base); err != nil {
		t.Fatalf("valid command: %v", err)
	}
}

func TestTimedOut(t *testing.T) {
	cases := []struct {
		name    string
		code    int
		elapsed time.Duration
		want    bool
	}{
		{"timeout stopped it with TERM", 124, 10 * time.Second, true},
		{"timeout had to KILL", 137, 20 * time.Second, true},
		{"killed before the timeout (memory limit)", 137, time.Second, false},
		{"ordinary failure", 1, 20 * time.Second, false},
		{"success", 0, time.Second, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := timedOut(c.code, c.elapsed, 10*time.Second); got != c.want {
				t.Errorf("timedOut(%d, %s) = %v, want %v", c.code, c.elapsed, got, c.want)
			}
		})
	}
}

// 長い出力は末尾の maxExecOutput バイトを持ち、捨てた長さを先頭の行で知らせる。短い出力はそのまま。
func TestTailBuffer_KeepsTail(t *testing.T) {
	var short tailBuffer
	_, _ = short.Write([]byte("ok\n"))
	if got := string(short.Bytes()); got != "ok\n" {
		t.Errorf("short = %q", got)
	}

	var long tailBuffer
	chunk := bytes.Repeat([]byte("x"), 1000)
	total := 0
	for total < 3*maxExecOutput {
		_, _ = long.Write(chunk)
		total += len(chunk)
	}
	_, _ = long.Write([]byte("FAIL: TestX\n"))
	total += len("FAIL: TestX\n")
	got := long.Bytes()
	header := fmt.Sprintf("…(先頭の %d バイトを省略)\n", total-maxExecOutput)
	if !bytes.HasPrefix(got, []byte(header)) {
		t.Errorf("先頭の行 = %q, want %q", got[:min(len(got), 60)], header)
	}
	if !bytes.HasSuffix(got, []byte("FAIL: TestX\n")) || len(got) != len(header)+maxExecOutput {
		t.Errorf("len = %d, want %d", len(got), len(header)+maxExecOutput)
	}
}

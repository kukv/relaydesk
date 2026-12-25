package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

const (
	testNamespace = "sandbox"
	fetcherImage  = "example/default:1"
)

// running は Pod のすべてのコンテナを動いている状態にする。
func running(pod *corev1.Pod) {
	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = nil
	for _, c := range pod.Spec.Containers {
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, corev1.ContainerStatus{
			Name: c.Name, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		})
	}
}

// updatePod は run の Pod を change で書き換える。
func updatePod(t *testing.T, client *fake.Clientset, id agentrun.ID, change func(*corev1.Pod)) {
	t.Helper()
	pods := client.CoreV1().Pods(testNamespace)
	pod, err := pods.Get(context.Background(), podName(id), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	change(pod)
	if _, err := pods.UpdateStatus(context.Background(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func terminateContainer(pod *corev1.Pod, name string) {
	for i, cs := range pod.Status.ContainerStatuses {
		if cs.Name == name {
			pod.Status.ContainerStatuses[i].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"}}
		}
	}
}

// newTestSandbox は作った Pod がすぐ Running になる fake の client で組む。
func newTestSandbox(t *testing.T, objects ...runtime.Object) (*K8s, *fake.Clientset) {
	t.Helper()
	client := fake.NewClientset(objects...)
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		running(action.(k8stesting.CreateAction).GetObject().(*corev1.Pod))
		return false, nil, nil
	})
	s := New(client, nil, testNamespace, fetcherImage)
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
	if len(pod.Spec.Containers) != 2 {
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
	sizes := map[string]string{}
	for _, v := range pod.Spec.Volumes {
		if v.EmptyDir == nil || v.EmptyDir.SizeLimit == nil {
			t.Fatalf("volume must be a limited emptyDir: %+v", v)
		}
		sizes[v.Name] = v.EmptyDir.SizeLimit.String()
	}
	if want := map[string]string{"workspace": "10Gi", "fetched": "10Gi", "fetch-lock": "16Mi"}; !maps.Equal(sizes, want) {
		t.Errorf("volumes = %v, want %v", sizes, want)
	}
	// run の 2 時間の上限より後に、クラスタの側でも止める。
	if d := pod.Spec.ActiveDeadlineSeconds; d == nil || *d != int64((150*time.Minute).Seconds()) {
		t.Errorf("activeDeadlineSeconds = %v, want 9000", d)
	}
}

// トークンを使う取得用のコンテナは、リポジトリのイメージでなく既定のイメージで動き、エージェントが書けるものを何も
// 載せない。エージェントのコンテナは、取得したものを読むだけ。プロセスの名前空間は分ける。
func TestEnsure_FetcherIsIsolatedFromAgent(t *testing.T) {
	s, client := newTestSandbox(t)
	id := agentrun.NewID()
	if err := s.Ensure(context.Background(), id, "example/custom:1"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	pod, err := client.CoreV1().Pods(testNamespace).Get(context.Background(), podName(id), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get pod: %v", err)
	}
	if share := pod.Spec.ShareProcessNamespace; share != nil && *share {
		t.Error("プロセスの名前空間を分けていない")
	}
	mounts := map[string]string{}
	for _, c := range pod.Spec.Containers {
		for _, m := range c.VolumeMounts {
			mode := "rw"
			if m.ReadOnly {
				mode = "ro"
			}
			mounts[c.Name] += m.Name + ":" + m.MountPath + ":" + mode + " "
		}
	}
	want := map[string]string{"sandbox": "workspace:/workspace:rw fetched:/fetched:ro ", "fetcher": "fetched:/fetched:rw fetch-lock:/fetch-lock:rw "}
	if !maps.Equal(mounts, want) {
		t.Errorf("mounts = %v, want %v", mounts, want)
	}
	c := pod.Spec.Containers[1]
	if c.Image != fetcherImage {
		t.Errorf("image = %q, want %q", c.Image, fetcherImage)
	}
	sc := c.SecurityContext
	if sc == nil || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
		sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot ||
		sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) {
		t.Errorf("securityContext = %+v", sc)
	}
	// ResourceQuota と LimitRange のある名前空間で動くよう、どのコンテナも requests・limits を持つ。
	for _, c := range pod.Spec.Containers {
		for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory, corev1.ResourceEphemeralStorage} {
			if c.Resources.Requests.Name(name, resource.DecimalSI).IsZero() || c.Resources.Limits.Name(name, resource.DecimalSI).IsZero() {
				t.Errorf("%s の %s に requests か limits が無い", c.Name, name)
			}
		}
	}
}

// Pod は 1 つでもコンテナが動けば Running になるので、すべてのコンテナが動くまで待つ。片方のイメージが取れなければ理由を返す。
func TestEnsure_WaitsForEveryContainer(t *testing.T) {
	for _, failing := range []bool{false, true} {
		t.Run(fmt.Sprintf("failing=%v", failing), func(t *testing.T) {
			s, client := newTestSandbox(t)
			client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
				pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
				running(pod)
				pod.Status.ContainerStatuses[1].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}
				return true, pod, client.Tracker().Add(withNamespace(pod))
			})
			gets := 0
			client.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
				gets++
				if gets < 4 {
					return false, nil, nil
				}
				obj, err := client.Tracker().Get(corev1.SchemeGroupVersion.WithResource("pods"), testNamespace, action.(k8stesting.GetAction).GetName())
				if err != nil {
					return true, nil, err
				}
				pod := obj.(*corev1.Pod).DeepCopy()
				running(pod)
				if failing {
					pod.Status.ContainerStatuses[1].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"}}
				}
				return true, pod, nil
			})

			err := s.Ensure(context.Background(), agentrun.NewID(), "example/sandbox:1")

			var startErr *appagentrun.SandboxStartError
			if failing && !errors.As(err, &startErr) || !failing && err != nil {
				t.Fatalf("err = %v", err)
			}
			if gets < 4 {
				t.Errorf("取得用のコンテナが動く前に終えた(gets = %d)", gets)
			}
		})
	}
}

func withNamespace(pod *corev1.Pod) *corev1.Pod {
	pod.Namespace = testNamespace
	return pod
}

// どちらのコンテナが落ちても(OOM など。Pod は残りのコンテナで Running のまま)、作業場所が消えたものとして扱う。
func TestContainerTerminated_IsGone(t *testing.T) {
	for _, name := range []string{"sandbox", "fetcher"} {
		t.Run(name, func(t *testing.T) {
			s, client := newTestSandbox(t)
			ctx, id := context.Background(), agentrun.NewID()
			if err := s.Ensure(ctx, id, "example/sandbox:1"); err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			updatePod(t, client, id, func(pod *corev1.Pod) { terminateContainer(pod, name) })

			if _, err := s.Exec(ctx, id, appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second}); !errors.Is(err, appagentrun.ErrSandboxGone) {
				t.Fatalf("Exec: err = %v, want ErrSandboxGone", err)
			}
			if err := s.Ensure(ctx, id, "example/sandbox:1"); err != nil {
				t.Fatalf("Ensure again: %v, want recreated", err)
			}
			pod, err := client.CoreV1().Pods(testNamespace).Get(ctx, podName(id), metav1.GetOptions{})
			if err != nil || isTerminated(pod) {
				t.Errorf("pod = %+v, err = %v, want recreated", pod, err)
			}
		})
	}
}

// 前の版の agent が立てた、取得用のコンテナの無い Pod は使えない。どの操作でも、消して 1 回だけ ErrSandboxGone を返す
// (push していない変更が消えたことをエージェントに知らせる)。
func TestPodWithoutFetcher_IsRemovedAndGone(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*K8s, agentrun.ID) error{
		"Ensure": func(s *K8s, id agentrun.ID) error { return s.Ensure(ctx, id, "example/sandbox:1") },
		"Exec": func(s *K8s, id agentrun.ID) error {
			_, err := s.Exec(ctx, id, appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second})
			return err
		},
		"Fetch": func(s *K8s, id agentrun.ID) error {
			_, err := s.Fetch(ctx, id, appagentrun.FetchCommand{Args: []string{"true"}, Timeout: time.Second})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			id := agentrun.NewID()
			old := newPod(id, "example/sandbox:1", fetcherImage)
			old.Namespace = testNamespace
			old.Spec.Containers = old.Spec.Containers[:1]
			running(old)
			s, _ := newTestSandbox(t, old)

			if err := call(s, id); !errors.Is(err, appagentrun.ErrSandboxGone) {
				t.Fatalf("err = %v, want ErrSandboxGone", err)
			}
			if _, err := s.Exec(ctx, id, appagentrun.ExecCommand{Args: []string{"true"}, Timeout: time.Second}); !errors.Is(err, appagentrun.ErrNoSandbox) {
				t.Errorf("second: err = %v, want ErrNoSandbox", err)
			}
			if err := s.Ensure(ctx, id, "example/sandbox:1"); err != nil {
				t.Errorf("Ensure again: %v", err)
			}
		})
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
			s := New(client, nil, testNamespace, fetcherImage)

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
	s := New(client, nil, testNamespace, fetcherImage)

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
	s := New(client, nil, testNamespace, fetcherImage)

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
	existing := withNamespace(newPod(id, "example/sandbox:1", fetcherImage))
	running(existing)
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
	s := New(client, nil, testNamespace, fetcherImage)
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
		s := New(client, nil, testNamespace, fetcherImage)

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
	s := New(client, nil, testNamespace, fetcherImage)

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

func TestFetchExec_SecretsOnlyInStdin(t *testing.T) {
	cmd := appagentrun.FetchCommand{
		Args:    []string{"git", "clone", "https://example.invalid/repo.git"},
		Secrets: map[string]string{"B_TOKEN": "ghs_secretvalue", "A_HEADER": "Authorization: basic c2VjcmV0"},
		Timeout: 90 * time.Second,
	}

	c, err := fetchExec(cmd)
	if err != nil {
		t.Fatal(err)
	}

	if c.container != "fetcher" {
		t.Errorf("container = %q", c.container)
	}
	for _, a := range c.args {
		for _, v := range cmd.Secrets {
			if strings.Contains(a, v) {
				t.Errorf("arg %q contains a secret", a)
			}
		}
	}
	if tail := c.args[len(c.args)-3:]; !slices.Equal(tail, cmd.Args) {
		t.Errorf("args must end with the command: %q", c.args)
	}
	if want := "A_HEADER=Authorization: basic c2VjcmV0\nB_TOKEN=ghs_secretvalue\n\n"; string(c.stdin) != want {
		t.Errorf("stdin = %q, want %q", c.stdin, want)
	}
}

func TestTimeoutArgs(t *testing.T) {
	got := timeoutArgs(90*time.Second, "true")
	if want := []string{"timeout", "-k", killAfter, "90", "true"}; !slices.Equal(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
}

func TestFetchExec_RejectsUnsafeSecrets(t *testing.T) {
	cases := map[string]map[string]string{
		"newline in value": {"TOKEN": "a\nb"},
		"bad name":         {"A=B": "x"},
		"empty name":       {"": "x"},
	}
	for name, secrets := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := fetchExec(appagentrun.FetchCommand{Args: []string{"true"}, Secrets: secrets, Timeout: time.Second}); err == nil {
				t.Fatal("want error")
			}
		})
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

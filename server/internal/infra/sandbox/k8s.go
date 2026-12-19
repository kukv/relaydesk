// Package sandbox は run ごとの作業場所を k8s の Pod で立て、appagentrun.Sandbox を満たす。
// 作業場所に秘密を渡すときは exec の標準入力に載せる(exec のコマンドはリクエストの URL に入り、
// apiserver の監査ログに残りうるので、引数・Pod の spec には載せない)。
package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"
	"k8s.io/streaming/pkg/httpstream"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

const (
	podNamePrefix = "relaydesk-sandbox-"
	containerName = "sandbox"
	workspaceDir  = "/workspace"

	labelManagedBy = "app.kubernetes.io/managed-by"
	managedByValue = "relaydesk"
	labelRun       = "relaydesk.dev/run"

	// sandboxUID は作業場所のプロセスを動かす root でない利用者。
	sandboxUID = 1000

	cpuAmount    = "2"
	memoryAmount = "4Gi"
	// ephemeralRequest・ephemeralLimit はノードのディスクに使える場所。kubelet は、コンテナの書き込み層・ログと
	// emptyDir(/workspace)を合わせて limit と比べるので、HOME の Go のキャッシュと clone したリポジトリは合わせて
	// ephemeralLimit まで。workspaceSize は /workspace だけの上限。超えた Pod はノードに追い出される(作業場所が
	// 消えた扱いになる)。
	ephemeralRequest = "1Gi"
	ephemeralLimit   = "10Gi"
	workspaceSize    = "10Gi"
	// activeDeadline は Pod が動ける時間の上限。run の 2 時間の上限で消し損ねた Pod を、クラスタの側でも止める。
	activeDeadline = 150 * time.Minute

	// startTimeout は Pod を作ってから Running になるまで待つ上限。
	startTimeout = 5 * time.Minute
	// killAfter は時間切れで TERM を送ってから KILL するまでの猶予(timeout -k の値)。
	killAfter = "10s"
	// streamMargin はコンテナの中の timeout が先に効くよう、手元の待ちに足す余裕。
	streamMargin = 30 * time.Second

	// maxExecOutput は stdout・stderr それぞれで持つ長さの上限。超えた分は先頭から捨てる。
	maxExecOutput = 1 << 20

	// exitTimedOut は coreutils の timeout が時間切れで止めたときの終了コード。
	exitTimedOut = 124
	// exitKilled は KILL で止まったときの終了コード(128+9)。timeout が -k で KILL まで送ったときもこれになる。
	exitKilled = 137
)

// envPrelude は標準入力の先頭の K=V の行を空行まで読んで export し、残りの標準入力のまま引数を exec する。
// read は改行までしか読まないので、空行の後ろはそのままコマンドに届く。
const envPrelude = `while IFS= read -r __kv; do [ -z "$__kv" ] && break; export "$__kv"; done; exec "$@"`

var secretNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// K8s は appagentrun.Sandbox の k8s の実装。
type K8s struct {
	client     kubernetes.Interface
	restConfig *rest.Config
	namespace  string

	pollInterval time.Duration

	mu sync.Mutex
	// started はこのプロセスが Ensure で立てた(動くのを確かめた)run。消えたのを ErrSandboxGone と ErrNoSandbox に分けるのに使う。
	started map[agentrun.ID]struct{}
}

var _ appagentrun.Sandbox = (*K8s)(nil)

// NewInCluster はクラスタの中の設定(ServiceAccount)で client を作る。
func NewInCluster(namespace string) (*K8s, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("sandbox: in-cluster config: %w", err)
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("sandbox: client: %w", err)
	}
	return New(client, cfg, namespace), nil
}

// New は client と設定から組む。restConfig は Exec(pods/exec)に使う。
func New(client kubernetes.Interface, restConfig *rest.Config, namespace string) *K8s {
	return &K8s{
		client:       client,
		restConfig:   restConfig,
		namespace:    namespace,
		pollInterval: time.Second,
		started:      map[agentrun.ID]struct{}{},
	}
}

func podName(id agentrun.ID) string {
	return podNamePrefix + id.String()
}

// Ensure は Pod が無ければ作り、Running になるまで待つ。終わった・消えかけの Pod があれば消してから作り直す。
// このプロセスが立てた Pod が無い・終わっていれば、作り直さずに ErrSandboxGone を返して記録を消す(消えた回数を
// 数えてエージェントに知らせる。次の呼び出しで作り直す)。
func (s *K8s) Ensure(ctx context.Context, id agentrun.ID, image string) error {
	pods := s.client.CoreV1().Pods(s.namespace)
	pod, err := pods.Get(ctx, podName(id), metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return ensureFailure("get pod", err)
	}
	if apierrors.IsNotFound(err) || isTerminated(pod) {
		if s.forget(id) {
			return appagentrun.ErrSandboxGone
		}
	}
	switch {
	case apierrors.IsNotFound(err):
		pod = nil
	case isTerminated(pod):
		if err := s.deleteAndWait(ctx, id); err != nil {
			return err
		}
		pod = nil
	}
	if pod == nil {
		// 別の agent が先に作っていたら、それが動くのを待つ。
		if _, err := pods.Create(ctx, newPod(id, image), metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return ensureFailure("create pod", err)
		}
	}
	if err := s.waitRunning(ctx, id); err != nil {
		var startErr *appagentrun.SandboxStartError
		if errors.As(err, &startErr) {
			// 動かない Pod を残さない。消すのに失敗しても List の掃除が拾う。
			_ = pods.Delete(context.WithoutCancel(ctx), podName(id), deleteNow())
		}
		return err
	}
	s.mu.Lock()
	s.started[id] = struct{}{}
	s.mu.Unlock()
	return nil
}

// waitRunning は Pod が Running になるまで待つ。イメージが取れない・コンテナを作れない・startTimeout を過ぎたら *SandboxStartError。
func (s *K8s) waitRunning(ctx context.Context, id agentrun.ID) error {
	deadline := time.Now().Add(startTimeout)
	for {
		pod, err := s.client.CoreV1().Pods(s.namespace).Get(ctx, podName(id), metav1.GetOptions{})
		if err != nil {
			return ensureFailure("get pod", err)
		}
		if pod.Status.Phase == corev1.PodRunning {
			return nil
		}
		if reason := startFailure(pod); reason != "" {
			return &appagentrun.SandboxStartError{Reason: reason}
		}
		if time.Now().After(deadline) {
			return &appagentrun.SandboxStartError{Reason: "作業場所が 5 分のうちに動き始めなかった"}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.pollInterval):
		}
	}
}

// startFailure は待っても動かない Pod の理由を返す。待てば動くかもしれないなら空。
func startFailure(pod *corev1.Pod) string {
	if isTerminated(pod) {
		return "作業場所が動き始める前に終わった(" + string(pod.Status.Phase) + ")"
	}
	for _, cs := range pod.Status.ContainerStatuses {
		w := cs.State.Waiting
		if w == nil {
			continue
		}
		switch w.Reason {
		case "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "ErrImageNeverPull":
			return "作業場所のイメージを取れなかった(" + w.Reason + "): " + w.Message
		case "CreateContainerConfigError", "CreateContainerError":
			return "作業場所のコンテナを作れなかった(" + w.Reason + "): " + w.Message
		}
	}
	return ""
}

func isTerminated(pod *corev1.Pod) bool {
	return pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded
}

// deleteAndWait は Pod を消し、無くなるまで待つ(同じ名前で作り直すため)。
func (s *K8s) deleteAndWait(ctx context.Context, id agentrun.ID) error {
	pods := s.client.CoreV1().Pods(s.namespace)
	if err := pods.Delete(ctx, podName(id), deleteNow()); err != nil && !apierrors.IsNotFound(err) {
		return ensureFailure("delete pod", err)
	}
	for {
		_, err := pods.Get(ctx, podName(id), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return ensureFailure("get pod", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.pollInterval):
		}
	}
}

// ensureFailure は Pod を立てる間の API の失敗 err を分ける。クラスタが拒んだ(権限・ポリシー・不正な spec)なら呼び
// 直しても変わらないので *SandboxStartError、ほかは ErrSandboxUnavailable。割り当て(ResourceQuota)の超過は、ほかの
// run の Pod が消えれば空くので、ErrSandboxUnavailable を包んだ *SandboxStartError にする(Executor が呼び直し、尽きたら
// 理由を見せる)。Reason にはクラスタの生の文(ホスト名などを含みうる)を入れず、Err に持たせる(ログにだけ出る)。
func ensureFailure(what string, err error) error {
	var reason string
	switch {
	case apierrors.IsForbidden(err) && strings.Contains(err.Error(), "exceeded quota"):
		return &appagentrun.SandboxStartError{
			Reason: "作業場所の資源の割り当て(ResourceQuota)を超えたまま、待っても空かなかった",
			Err:    fmt.Errorf("%w: sandbox: %s: %w", appagentrun.ErrSandboxUnavailable, what, err),
		}
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		reason = "クラスタが作業場所を立てるのを拒んだ(権限の不足・ポリシーなど)"
	case apierrors.IsInvalid(err):
		reason = "クラスタが作業場所の設定を受け付けなかった(イメージの名前など)"
	default:
		return fmt.Errorf("%w: sandbox: %s: %w", appagentrun.ErrSandboxUnavailable, what, err)
	}
	return &appagentrun.SandboxStartError{Reason: reason, Err: fmt.Errorf("sandbox: %s: %w", what, err)}
}

// execFailure はコマンドを動かす前の API の失敗 err を分ける。拒まれたら ErrSandboxDenied、ほかは
// ErrSandboxUnavailable。
func execFailure(what string, err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return fmt.Errorf("%w: sandbox: %s: %w", appagentrun.ErrSandboxDenied, what, err)
	}
	return fmt.Errorf("%w: sandbox: %s: %w", appagentrun.ErrSandboxUnavailable, what, err)
}

// streamFailure は exec の流れの失敗 err を分ける。拒まれたら ErrSandboxDenied、ほかはコマンドが動いたかわからない
// ので ErrSandboxInterrupted(呼び直さない)。
func streamFailure(err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return fmt.Errorf("%w: sandbox: exec: %w", appagentrun.ErrSandboxDenied, err)
	}
	return fmt.Errorf("%w: sandbox: exec: %w", appagentrun.ErrSandboxInterrupted, err)
}

func deleteNow() metav1.DeleteOptions {
	grace := int64(0)
	return metav1.DeleteOptions{GracePeriodSeconds: &grace}
}

func newPod(id agentrun.ID, image string) *corev1.Pod {
	uid := int64(sandboxUID)
	deadline := int64(activeDeadline.Seconds())
	workspaceLimit := resource.MustParse(workspaceSize)
	requests := corev1.ResourceList{
		corev1.ResourceCPU:              resource.MustParse(cpuAmount),
		corev1.ResourceMemory:           resource.MustParse(memoryAmount),
		corev1.ResourceEphemeralStorage: resource.MustParse(ephemeralRequest),
	}
	limits := corev1.ResourceList{
		corev1.ResourceCPU:              resource.MustParse(cpuAmount),
		corev1.ResourceMemory:           resource.MustParse(memoryAmount),
		corev1.ResourceEphemeralStorage: resource.MustParse(ephemeralLimit),
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: podName(id),
			Labels: map[string]string{
				labelManagedBy: managedByValue,
				labelRun:       id.String(),
			},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			ActiveDeadlineSeconds:        &deadline,
			AutomountServiceAccountToken: new(false),
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser:      &uid,
				RunAsGroup:     &uid,
				FSGroup:        &uid,
				RunAsNonRoot:   new(true),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name:       containerName,
				Image:      image,
				Command:    []string{"sleep", "infinity"},
				WorkingDir: workspaceDir,
				VolumeMounts: []corev1.VolumeMount{{
					Name:      "workspace",
					MountPath: workspaceDir,
				}},
				Resources: corev1.ResourceRequirements{Requests: requests, Limits: limits},
				SecurityContext: &corev1.SecurityContext{
					RunAsUser:                &uid,
					RunAsNonRoot:             new(true),
					AllowPrivilegeEscalation: new(false),
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
			}},
			Volumes: []corev1.Volume{{
				Name:         "workspace",
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &workspaceLimit}},
			}},
		},
	}
}

// Exec は pods/exec でコマンドを動かす。Pod が無い・終わっていれば ErrSandboxGone か ErrNoSandbox。
func (s *K8s) Exec(ctx context.Context, id agentrun.ID, cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
	if err := validateCommand(cmd); err != nil {
		return appagentrun.ExecResult{}, err
	}
	if err := s.checkAlive(ctx, id); err != nil {
		return appagentrun.ExecResult{}, err
	}

	req := s.client.CoreV1().RESTClient().Post().
		Resource("pods").Namespace(s.namespace).Name(podName(id)).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: containerName,
			Command:   execArgs(cmd),
			Stdin:     true,
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)
	executor, err := newExecutor(s.restConfig, req.URL())
	if err != nil {
		return appagentrun.ExecResult{}, execFailure("exec", err)
	}

	streamCtx, cancel := context.WithTimeout(ctx, cmd.Timeout+streamMargin)
	defer cancel()
	stdout, stderr := &tailBuffer{}, &tailBuffer{}
	start := time.Now()
	err = executor.StreamWithContext(streamCtx, remotecommand.StreamOptions{
		Stdin:  bytes.NewReader(execStdin(cmd)),
		Stdout: stdout,
		Stderr: stderr,
	})
	result := appagentrun.ExecResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var exitErr utilexec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		result.ExitCode = exitErr.ExitStatus()
		result.TimedOut = timedOut(result.ExitCode, time.Since(start), cmd.Timeout)
	case ctx.Err() != nil:
		return appagentrun.ExecResult{}, ctx.Err()
	default:
		// 途中で Pod が消えたなら、そちらを理由にする(Pod を読めないときは流れの失敗として返す)。
		aliveErr := s.checkAlive(context.WithoutCancel(ctx), id)
		if errors.Is(aliveErr, appagentrun.ErrSandboxGone) || errors.Is(aliveErr, appagentrun.ErrNoSandbox) {
			return appagentrun.ExecResult{}, aliveErr
		}
		if streamCtx.Err() != nil {
			result.TimedOut = true
			return result, nil
		}
		return appagentrun.ExecResult{}, streamFailure(err)
	}
	return result, nil
}

// timedOut は終了コードと掛かった時間から、timeout が時間切れで止めたかを見分ける。
// 137 はメモリの上限で KILL されたときにもなるので、Timeout を過ぎていたときだけ時間切れとみなす。
func timedOut(exitCode int, elapsed, timeout time.Duration) bool {
	switch exitCode {
	case exitTimedOut:
		return true
	case exitKilled:
		return elapsed >= timeout
	}
	return false
}

// newExecutor は WebSocket で繋ぎ、apiserver が受けなければ SPDY に戻る。
func newExecutor(cfg *rest.Config, u *url.URL) (remotecommand.Executor, error) {
	ws, err := remotecommand.NewWebSocketExecutor(cfg, "GET", u.String())
	if err != nil {
		return nil, fmt.Errorf("sandbox: websocket executor: %w", err)
	}
	spdy, err := remotecommand.NewSPDYExecutor(cfg, "POST", u)
	if err != nil {
		return nil, fmt.Errorf("sandbox: spdy executor: %w", err)
	}
	return remotecommand.NewFallbackExecutor(ws, spdy, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
}

// checkAlive は Pod が動いているかを確かめる。無い・終わっているとき、このプロセスが立てた記録があれば
// ErrSandboxGone を返して記録を消し(同じ消失を 2 回数えない)、無ければ ErrNoSandbox。
func (s *K8s) checkAlive(ctx context.Context, id agentrun.ID) error {
	pod, err := s.client.CoreV1().Pods(s.namespace).Get(ctx, podName(id), metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return execFailure("get pod", err)
	}
	if err == nil && !isTerminated(pod) {
		return nil
	}
	if s.forget(id) {
		return appagentrun.ErrSandboxGone
	}
	return appagentrun.ErrNoSandbox
}

// forget は run をこのプロセスが立てた記録から消し、記録があったかを返す(同じ消失を 2 回数えない)。
func (s *K8s) forget(id agentrun.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.started[id]
	delete(s.started, id)
	return ok
}

// Remove は Pod を消す。無ければ何もしない。
func (s *K8s) Remove(ctx context.Context, id agentrun.ID) error {
	err := s.client.CoreV1().Pods(s.namespace).Delete(ctx, podName(id), deleteNow())
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("sandbox: delete pod: %w", err)
	}
	s.mu.Lock()
	delete(s.started, id)
	s.mu.Unlock()
	return nil
}

// List は relaydesk が立てた Pod の run の ID を返す。ラベルが ID として読めない Pod は飛ばす。
func (s *K8s) List(ctx context.Context) ([]agentrun.ID, error) {
	pods, err := s.client.CoreV1().Pods(s.namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labelManagedBy + "=" + managedByValue,
	})
	if err != nil {
		return nil, fmt.Errorf("sandbox: list pods: %w", err)
	}
	ids := make([]agentrun.ID, 0, len(pods.Items))
	for _, p := range pods.Items {
		id, err := agentrun.ParseID(p.Labels[labelRun])
		if err != nil {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// validateCommand は Secrets を標準入力の行として読み違えずに渡せるかを確かめる。
func validateCommand(cmd appagentrun.ExecCommand) error {
	if len(cmd.Args) == 0 {
		return errors.New("sandbox: exec: no command")
	}
	if cmd.Timeout <= 0 {
		return errors.New("sandbox: exec: timeout must be positive")
	}
	for k, v := range cmd.Secrets {
		if !secretNamePattern.MatchString(k) {
			return fmt.Errorf("sandbox: exec: invalid secret name %q", k)
		}
		if strings.ContainsAny(v, "\n\x00") {
			// 値は出さない。
			return fmt.Errorf("sandbox: exec: secret %s must be a single line", k)
		}
	}
	return nil
}

// execArgs は exec に渡すコマンドを組む。Secrets の値は入れない(標準入力で渡す)。
func execArgs(cmd appagentrun.ExecCommand) []string {
	secs := max(int64(math.Ceil(cmd.Timeout.Seconds())), 1)
	args := []string{"timeout", "-k", killAfter, strconv.FormatInt(secs, 10), "sh", "-c", envPrelude, "sh"}
	return append(args, cmd.Args...)
}

// execStdin は標準入力を組む。Secrets の K=V の行(名前の順)・空行・Stdin の順。
func execStdin(cmd appagentrun.ExecCommand) []byte {
	var b bytes.Buffer
	for _, k := range slices.Sorted(maps.Keys(cmd.Secrets)) {
		b.WriteString(k + "=" + cmd.Secrets[k] + "\n")
	}
	b.WriteByte('\n')
	b.Write(cmd.Stdin)
	return b.Bytes()
}

// tailBuffer は末尾の maxExecOutput バイトだけを持ち、それより前は捨てる(流れは止めない)。テストやビルドの失敗は
// 長い出力の末尾に出るため。
type tailBuffer struct {
	buf     []byte
	dropped int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	// 上限の 2 倍までためてから詰める(書くたびに詰め直さない)。
	if len(t.buf) > 2*maxExecOutput {
		cut := len(t.buf) - maxExecOutput
		t.dropped += cut
		t.buf = append(t.buf[:0], t.buf[cut:]...)
	}
	return len(p), nil
}

// Bytes は持っている末尾を返す。捨てた分があれば、先頭に「…(先頭の N バイトを省略)」の行を付ける。
func (t *tailBuffer) Bytes() []byte {
	dropped := t.dropped
	b := t.buf
	if len(b) > maxExecOutput {
		dropped += len(b) - maxExecOutput
		b = b[len(b)-maxExecOutput:]
	}
	if dropped == 0 {
		return slices.Clone(b)
	}
	return append([]byte(fmt.Sprintf("…(先頭の %d バイトを省略)\n", dropped)), b...)
}

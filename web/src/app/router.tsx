import {
  Navigate,
  Outlet,
  createRootRoute,
  createRoute,
  createRouter,
  stripSearchParams,
  useLocation,
  useNavigate,
  type RouterHistory,
} from "@tanstack/react-router";
import { useCallback, useEffect, useState, type ReactNode } from "react";
import { ApiError } from "../api/client";
import { InboxPage } from "../features/inbox/InboxPage";
import { MyTasksPage } from "../features/mytasks/MyTasksPage";
import { MilestonesTab } from "../features/project/MilestonesTab";
import { OverviewTab } from "../features/project/OverviewTab";
import { isProjectTab, ProjectLayout } from "../features/project/ProjectLayout";
import { ProjectListPage } from "../features/project/ProjectListPage";
import { ProjectSettingsTab } from "../features/project/ProjectSettingsTab";
import { TasksTab } from "../features/project/TasksTab";
import { WorkflowTab } from "../features/project/WorkflowTab";
import { AccountDisabledPage } from "../features/session/AccountDisabledPage";
import { CallbackPage } from "../features/session/CallbackPage";
import { ConnectionsPage } from "../features/session/ConnectionsPage";
import { InvitationsPage } from "../features/session/InvitationsPage";
import { OAuthConsentPage } from "../features/session/OAuthConsentPage";
import { isUnauthenticated, useSession } from "../features/session/useSession";
import { WelcomePage } from "../features/session/WelcomePage";
import { GithubAppCreatedPage } from "../features/settings/GithubAppCreatedPage";
import { isSettingsSection, SettingsLayout } from "../features/settings/SettingsLayout";
import { TaskPage } from "../features/task/TaskPage";
import {
  defaultViewState,
  parseViewState,
  viewSearch,
  type TaskViewSearch,
  type ViewState,
} from "../features/tasks/view";
import { SystemAdminPage } from "../features/workspace/SystemAdminPage";
import {
  lastWorkspaceId,
  rememberWorkspace,
  useWorkspace,
  useWorkspaces,
  type Workspace,
} from "../features/workspace/useWorkspaces";
import { ErrorState } from "../ui/ErrorState";
import { Spinner } from "../ui/Spinner";
import { NoticeHost } from "./NoticeHost";
import { rememberReturnTo, takeReturnTo } from "./returnTo";
import { Shell } from "./Shell";
import { useSignOut } from "./useSignOut";
import { useWorkspaceEvents } from "./useWorkspaceEvents";

// 画面のコンポーネントは features/ に置き、ここでは経路の値と遷移(navigate)を props で渡すだけにする。
// 画面が router に依存しないので、Story でそのまま描ける。

export function Loading() {
  return (
    <div className="flex min-h-svh items-center justify-center bg-ground text-ink-sub">
      <Spinner />
    </div>
  );
}

export function SessionError({ onRetry, retrying }: { onRetry: () => void; retrying: boolean }) {
  return (
    <main className="flex min-h-svh items-center justify-center bg-ground p-4">
      <ErrorState message="サーバーに接続できませんでした" onRetry={onRetry} retrying={retrying} />
    </main>
  );
}

function RootLayout() {
  return (
    <>
      <Outlet />
      <NoticeHost />
    </>
  );
}

// サインインした後の画面の共通の枠。セッションを確立する(postSession)までは他の API を呼ばない
// (未登録の利用者は 403 になる)ので、子の画面はセッションが整ってから描く。
function SessionLayout() {
  const session = useSession();
  if (session.data !== undefined) {
    return <Outlet />;
  }
  if (session.isPending) {
    return <Loading />;
  }
  if (isUnauthenticated(session.error)) {
    return <ToWelcome />;
  }
  return <SessionError onRetry={() => void session.refetch()} retrying={session.isFetching} />;
}

// 未サインインでウェルカム画面へ回す。開こうとした画面を覚え、サインインの後(/auth/callback)にそこへ戻す。
function ToWelcome() {
  const navigate = useNavigate();
  const location = useLocation();
  // 開こうとした場所は最初の 1 回だけ取る(/welcome へ移った後の場所で上書きしない)
  const [target] = useState(() => location.pathname + location.searchStr);
  useEffect(() => {
    rememberReturnTo(target);
    void navigate({ to: "/welcome", replace: true });
  }, [navigate, target]);
  return null;
}

// 最後に開いたワークスペースへ。一覧に無ければ先頭、所属が無ければ招待へ。
function IndexPage() {
  const workspaces = useWorkspaces();
  // 古い一覧(外されたワークスペースを含む)で決めないよう、取り直している間は待つ
  if (workspaces.isFetching || workspaces.isPending) {
    return <Loading />;
  }
  if (workspaces.data === undefined) {
    return <SessionError onRetry={() => void workspaces.refetch()} retrying={false} />;
  }
  const list = workspaces.data;
  if (list.length === 0) {
    return <Navigate to="/invitations" replace />;
  }
  const last = lastWorkspaceId();
  const target = list.find((w) => w.id === last) ?? list[0];
  return <Navigate to="/w/$workspaceId" params={{ workspaceId: target.id }} replace />;
}

function AccountDisabledRoutePage() {
  const signOut = useSignOut();
  return <AccountDisabledPage onSignOut={() => void signOut()} />;
}

function CallbackRoutePage() {
  const navigate = useNavigate();
  // サインインの前に開こうとしていた画面があればそこへ、無ければ / へ
  const onSignedIn = useCallback(() => void navigate({ href: takeReturnTo(), replace: true }), [navigate]);
  return (
    <CallbackPage
      onSignedIn={onSignedIn}
      onBackToWelcome={() => void navigate({ to: "/welcome", replace: true })}
    />
  );
}

function useOpenWorkspace() {
  const navigate = useNavigate();
  return (workspaceId: string) => void navigate({ to: "/w/$workspaceId", params: { workspaceId } });
}

function InvitationsRoutePage() {
  const me = useSession().data;
  const navigate = useNavigate();
  const openWorkspace = useOpenWorkspace();
  const signOut = useSignOut();
  const hasWorkspaces = (useWorkspaces().data?.length ?? 0) > 0;
  if (me === undefined) {
    return null;
  }
  return (
    <InvitationsPage
      me={me}
      onOpenWorkspace={openWorkspace}
      onOpenAdmin={() => void navigate({ to: "/admin" })}
      // / は最後に開いたワークスペースへ移る
      onBackToWorkspace={hasWorkspaces ? () => void navigate({ to: "/" }) : undefined}
      onSignOut={() => void signOut()}
    />
  );
}

// GitHub で App を作った後の戻り。code は数字だけでも文字列のまま渡したいので、解釈前のクエリから読む
function GithubAppCreatedRoutePage() {
  const navigate = useNavigate();
  const search = new URLSearchParams(useLocation().searchStr);
  const onDone = useCallback(
    (workspaceId: string) =>
      void navigate({
        to: "/w/$workspaceId/settings/$section",
        params: { workspaceId, section: "github" },
        // 使い終わった code の戻りの URL を履歴に残さない
        replace: true,
      }),
    [navigate],
  );
  return (
    <GithubAppCreatedPage
      code={search.get("code") ?? undefined}
      state={search.get("state") ?? undefined}
      onDone={onDone}
      onBack={() => void navigate({ to: "/" })}
    />
  );
}

// 承認の依頼の id は URL の request から読む。戻り先への遷移は SPA の外(loopback)なので window.location で行う
function OAuthConsentRoutePage() {
  const requestId = new URLSearchParams(useLocation().searchStr).get("request") ?? undefined;
  return <OAuthConsentPage requestId={requestId} onRedirect={(url) => window.location.assign(url)} />;
}

function ConnectionsRoutePage() {
  const navigate = useNavigate();
  // / は最後に開いたワークスペースへ移る
  return <ConnectionsPage onBack={() => void navigate({ to: "/" })} />;
}

function AdminRoutePage() {
  const me = useSession().data;
  const navigate = useNavigate();
  const openWorkspace = useOpenWorkspace();
  if (me === undefined) {
    return null;
  }
  if (!me.systemAdmin) {
    return <Navigate to="/" replace />;
  }
  return (
    <SystemAdminPage
      meId={me.id}
      onBack={() => void navigate({ to: "/" })}
      onOpenWorkspace={openWorkspace}
    />
  );
}

// 所属を確かめたワークスペースの中。イベントに接続し、最後に開いたワークスペースとして覚える。
function WorkspaceScope({ workspace, children }: { workspace: Workspace; children: ReactNode }) {
  useWorkspaceEvents(workspace.id);
  useEffect(() => rememberWorkspace(workspace.id), [workspace.id]);
  // ワークスペースを切り替えたらシェルの state(開いていたダイアログなど)を持ち越さない
  return (
    <Shell key={workspace.id} workspaceId={workspace.id}>
      {children}
    </Shell>
  );
}

function WorkspaceLayout() {
  const { workspaceId } = workspaceRoute.useParams();
  const workspace = useWorkspace(workspaceId);
  // 無い・メンバーでない(404)ワークスペースは / へ戻す。/ は一覧を取り直して行き先を決める
  if (workspace.error instanceof ApiError && workspace.error.status === 404) {
    return <Navigate to="/" replace />;
  }
  if (workspace.data !== undefined) {
    return (
      <WorkspaceScope workspace={workspace.data}>
        <Outlet />
      </WorkspaceScope>
    );
  }
  if (workspace.isPending) {
    return <Loading />;
  }
  return <SessionError onRetry={() => void workspace.refetch()} retrying={workspace.isFetching} />;
}

function ProjectListRoutePage({ archived = false }: { archived?: boolean }) {
  const { workspaceId } = workspaceRoute.useParams();
  const navigate = useNavigate();
  return (
    <ProjectListPage
      workspaceId={workspaceId}
      archived={archived}
      onOpenProject={(projectId) =>
        void navigate({
          to: "/w/$workspaceId/projects/$projectId/$tab",
          params: { workspaceId, projectId, tab: "tasks" },
        })
      }
    />
  );
}

function InboxRoutePage() {
  const { workspaceId } = workspaceRoute.useParams();
  const navigate = useNavigate();
  // ワークスペースを切り替えたら選んだ通知・絞り込みを持ち越さない
  return <InboxPage key={workspaceId} workspaceId={workspaceId} onNavigate={(href) => void navigate({ href })} />;
}

function MyTasksRoutePage() {
  const { workspaceId } = workspaceRoute.useParams();
  const navigate = useNavigate();
  // ワークスペースを切り替えたら行の選択を持ち越さない
  return (
    <MyTasksPage
      key={workspaceId}
      workspaceId={workspaceId}
      onOpenTask={(taskKey) =>
        void navigate({ to: "/w/$workspaceId/tasks/$taskKey", params: { workspaceId, taskKey } })
      }
    />
  );
}

function SettingsRoutePage() {
  const { workspaceId, section } = settingsRoute.useParams();
  const navigate = useNavigate();
  // 知らない節は既定の節(一般)へ
  if (!isSettingsSection(section)) {
    return (
      <Navigate to="/w/$workspaceId/settings/$section" params={{ workspaceId, section: "general" }} replace />
    );
  }
  return (
    <SettingsLayout workspaceId={workspaceId} section={section} onNavigate={(href) => void navigate({ href })} />
  );
}

// サイドメニューから外した旧 URL(/teams・/agents)は、設定の同じ節へ置き換える
function SettingsRedirect({ section }: { section: "teams" | "agents" }) {
  const { workspaceId } = workspaceRoute.useParams();
  return <Navigate to="/w/$workspaceId/settings/$section" params={{ workspaceId, section }} replace />;
}

function ProjectRoutePage() {
  const { workspaceId, projectId, tab } = projectRoute.useParams();
  // validateSearch が不正な値を既定に戻した完全な状態を渡す
  const state = projectRoute.useSearch() as ViewState;
  const navigate = useNavigate();
  // 知らないタブは既定のタブ(タスク)へ
  if (!isProjectTab(tab)) {
    return (
      <Navigate
        to="/w/$workspaceId/projects/$projectId/$tab"
        params={{ workspaceId, projectId, tab: "tasks" }}
        replace
      />
    );
  }
  return (
    <ProjectLayout
      workspaceId={workspaceId}
      projectId={projectId}
      tab={tab}
      onSelectTab={(next) =>
        void navigate({
          to: "/w/$workspaceId/projects/$projectId/$tab",
          params: { workspaceId, projectId, tab: next },
        })
      }
    >
      {tab === "tasks" ? (
        <TasksTab
          workspaceId={workspaceId}
          projectId={projectId}
          state={state}
          onChangeState={(next) =>
            void navigate({
              to: "/w/$workspaceId/projects/$projectId/$tab",
              params: { workspaceId, projectId, tab },
              search: viewSearch(next),
            })
          }
          onOpenTask={(taskKey) =>
            void navigate({ to: "/w/$workspaceId/tasks/$taskKey", params: { workspaceId, taskKey } })
          }
        />
      ) : tab === "overview" ? (
        <OverviewTab key={projectId} workspaceId={workspaceId} projectId={projectId} />
      ) : tab === "milestones" ? (
        <MilestonesTab workspaceId={workspaceId} projectId={projectId} />
      ) : tab === "workflow" ? (
        <WorkflowTab workspaceId={workspaceId} projectId={projectId} onNavigate={(href) => void navigate({ href })} />
      ) : (
        <ProjectSettingsTab workspaceId={workspaceId} projectId={projectId} />
      )}
    </ProjectLayout>
  );
}

function TaskRoutePage() {
  const { workspaceId, taskKey } = taskRoute.useParams();
  const navigate = useNavigate();
  const onKeyChange = useCallback(
    // 別のプロジェクトへ移ったタスクは新しいキーの URL に置き換える(履歴を増やさない)
    (next: string) =>
      void navigate({ to: "/w/$workspaceId/tasks/$taskKey", params: { workspaceId, taskKey: next }, replace: true }),
    [navigate, workspaceId],
  );
  return (
    <TaskPage
      workspaceId={workspaceId}
      taskKey={taskKey}
      onNavigate={(href) => void navigate({ href })}
      onKeyChange={onKeyChange}
    />
  );
}

const rootRoute = createRootRoute({ component: RootLayout });
const welcomeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/welcome",
  component: WelcomePage,
});
// セッションの外に置く(無効の利用者は postSession も 403 になる)
const disabledRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/disabled",
  component: AccountDisabledRoutePage,
});
const callbackRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/auth/callback",
  component: CallbackRoutePage,
});
const sessionRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: "session",
  component: SessionLayout,
});
const indexRoute = createRoute({
  getParentRoute: () => sessionRoute,
  path: "/",
  component: IndexPage,
});
const invitationsRoute = createRoute({
  getParentRoute: () => sessionRoute,
  path: "/invitations",
  component: InvitationsRoutePage,
});
const oauthConsentRoute = createRoute({
  getParentRoute: () => sessionRoute,
  path: "/oauth/consent",
  component: OAuthConsentRoutePage,
});
const connectionsRoute = createRoute({
  getParentRoute: () => sessionRoute,
  path: "/connections",
  component: ConnectionsRoutePage,
});
const adminRoute = createRoute({
  getParentRoute: () => sessionRoute,
  path: "/admin",
  component: AdminRoutePage,
});
const githubAppCreatedRoute = createRoute({
  getParentRoute: () => sessionRoute,
  path: "/github/app-created",
  component: GithubAppCreatedRoutePage,
});
const workspaceRoute = createRoute({
  getParentRoute: () => sessionRoute,
  path: "/w/$workspaceId",
  component: WorkspaceLayout,
});
// ワークスペースを開いたときの最初の画面
const workspaceIndexRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/",
  component: function WorkspaceIndex() {
    const { workspaceId } = workspaceRoute.useParams();
    return <Navigate to="/w/$workspaceId/inbox" params={{ workspaceId }} replace />;
  },
});
const inboxRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "inbox",
  component: InboxRoutePage,
});
const myTasksRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "my-tasks",
  component: MyTasksRoutePage,
});
const projectsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "projects",
  component: ProjectListRoutePage,
});
// サイドメニューの「アーカイブ済み」の行き先。アーカイブ済みのプロジェクトだけを並べる
const archivedProjectsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "projects/archived",
  component: () => <ProjectListRoutePage archived />,
});
const teamsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "teams",
  component: () => <SettingsRedirect section="teams" />,
});
const agentsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "agents",
  component: () => <SettingsRedirect section="agents" />,
});
const settingsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "settings/$section",
  component: SettingsRoutePage,
});
// タスクの表示の状態(表示・グループ・並べ替え・絞り込みなど)は search に持つ。不正な値は既定に戻して画面に渡す。
// 型ではどの項目も省略できるようにする(他の画面からの遷移で search を要らなくする)。
// validateSearch の結果は URL に書き戻されるので、既定の値は middleware で URL から落とす
const projectRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "projects/$projectId/$tab",
  validateSearch: (search: Record<string, unknown>): TaskViewSearch => parseViewState(search),
  search: { middlewares: [stripSearchParams<TaskViewSearch>(defaultViewState)] },
  component: ProjectRoutePage,
});
const taskRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "tasks/$taskKey",
  component: TaskRoutePage,
});

const routeTree = rootRoute.addChildren([
  welcomeRoute,
  disabledRoute,
  callbackRoute,
  sessionRoute.addChildren([
    indexRoute,
    invitationsRoute,
    oauthConsentRoute,
    connectionsRoute,
    adminRoute,
    githubAppCreatedRoute,
    workspaceRoute.addChildren([
      workspaceIndexRoute,
      inboxRoute,
      myTasksRoute,
      projectsRoute,
      archivedProjectsRoute,
      teamsRoute,
      agentsRoute,
      settingsRoute,
      projectRoute,
      taskRoute,
    ]),
  ]),
]);

export function createAppRouter(history?: RouterHistory) {
  return createRouter({ routeTree, history });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}

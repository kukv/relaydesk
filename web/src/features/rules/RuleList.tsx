import { SortableContext, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { Ellipsis, History, Plus, TriangleAlert } from "lucide-react";
import { useState } from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import { spaClick } from "../../app/spaLink";
import { Button } from "../../ui/Button";
import { Chip } from "../../ui/Chip";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { Switch } from "../../ui/Switch";
import { SortableArea, SortableRow } from "../settings/Sortable";
import { dropOrder, useWorkspaceProperties } from "../settings/useSettings";
import { useLabels, useProjectProperties, useStatuses, useTeams } from "../tasks/useTasks";
import type { Property } from "../tasks/view";
import { useMembers } from "../workspace/useMembers";
import { describeAction, describeCondition, describeTrigger, problemText, type RuleLookups } from "./ruleText";
import { RunLogDialog } from "./RunLogDialog";
import { useProjectRules, useReorderRules, useRuleMutations, useWorkspaceRules, type Rule } from "./useRules";

type Props = {
  workspaceId: string;
  // 渡せばそのプロジェクトの層、省けばワークスペースの層
  projectId?: string;
  // 「ルールを追加」を出す(ワークスペースの層は admin、プロジェクトの層はオーナー)。
  // 行ごとの切り替え・並べ替え・編集・削除は API の rule.canEdit で決める(層の単位の印は API に無い)
  canEdit: boolean;
  onCreate: () => void;
  onEdit: (rule: Rule) => void;
  // 実行の記録のタスク・設定のルールの節へのリンク
  onNavigate: (href: string) => void;
};

/** ルールの一覧(設定のルールの節・プロジェクトのワークフロータブ)。層ごとにルールとプロパティの定義を取る。 */
export function RuleList(props: Props) {
  return props.projectId === undefined ? (
    <WorkspaceRuleList {...props} />
  ) : (
    <ProjectRuleList {...props} projectId={props.projectId} />
  );
}

function WorkspaceRuleList(props: Props) {
  const rules = useWorkspaceRules(props.workspaceId);
  const properties = useWorkspaceProperties(props.workspaceId);
  return <RuleListBody {...props} rules={rules} properties={properties} propertyList={properties.data} />;
}

// プロジェクトの層のルールは、共通の定義とそのプロジェクト専用の定義を使う
function ProjectRuleList(props: Props & { projectId: string }) {
  const rules = useProjectRules(props.workspaceId, props.projectId);
  const properties = useProjectProperties(props.workspaceId, props.projectId);
  return (
    <RuleListBody
      {...props}
      rules={rules}
      properties={properties}
      propertyList={properties.data?.map((p) => p.property)}
    />
  );
}

function RuleListBody({
  workspaceId,
  projectId,
  canEdit,
  onCreate,
  onEdit,
  onNavigate,
  rules,
  properties,
  propertyList,
}: Props & { rules: UseQueryResult<Rule[]>; properties: UseQueryResult<unknown>; propertyList: Property[] | undefined }) {
  // 文に要る定義。揃うまでは描かない(「不明な〜」を一瞬出さない)
  const catalog = {
    statuses: useStatuses(workspaceId),
    labels: useLabels(workspaceId),
    members: useMembers(workspaceId),
    teams: useTeams(workspaceId),
  };
  const mutations = useRuleMutations(workspaceId);
  const reorder = useReorderRules(workspaceId, projectId);
  const [runsOf, setRunsOf] = useState<Rule | null>(null);
  const [deleting, setDeleting] = useState<Rule | null>(null);
  const queries = [rules, properties, ...Object.values(catalog)];
  const failed = queries.filter((q) => q.isError && q.data === undefined);

  let content;
  if (failed.length > 0) {
    content = (
      <ErrorState
        message="ルールを読み込めませんでした"
        onRetry={() => failed.forEach((q) => void q.refetch())}
        retrying={queries.some((q) => q.isFetching)}
      />
    );
  } else if (
    rules.data === undefined ||
    propertyList === undefined ||
    catalog.statuses.data === undefined ||
    catalog.labels.data === undefined ||
    catalog.members.data === undefined ||
    catalog.teams.data === undefined
  ) {
    content = (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else if (rules.data.length === 0) {
    content = (
      <EmptyState
        title="ルールはまだありません"
        description="ステータスの変化などをきっかけに、担当者やプロパティを自動で変えられます"
      />
    );
  } else {
    const list = rules.data;
    const lookups: RuleLookups = {
      statuses: catalog.statuses.data,
      labels: catalog.labels.data,
      members: catalog.members.data,
      teams: catalog.teams.data,
      properties: propertyList,
    };
    content = (
      <SortableArea
        id="rule-list"
        nameOf={(id) => list.find((r) => r.id === id)?.name ?? ""}
        onDrop={(activeId, overId) => {
          const ids = dropOrder(
            list.map((r) => r.id),
            activeId,
            overId,
          );
          if (ids !== null) reorder.mutate(ids);
        }}
      >
        <SortableContext items={list.map((r) => r.id)} strategy={verticalListSortingStrategy}>
          <RowList label="ルール">
            {list.map((rule) => (
              <SortableRow key={rule.id} id={rule.id} name={rule.name} sortable={rule.canEdit}>
                <RuleRow
                  rule={rule}
                  lookups={lookups}
                  onToggle={(enabled) => mutations.setEnabled.mutate({ ruleId: rule.id, enabled })}
                  onShowRuns={() => setRunsOf(rule)}
                  onEdit={() => onEdit(rule)}
                  onDelete={() => setDeleting(rule)}
                />
              </SortableRow>
            ))}
          </RowList>
        </SortableContext>
      </SortableArea>
    );
  }

  const settingsHref = `/w/${workspaceId}/settings/rules`;
  return (
    <SettingsSection
      title={projectId === undefined ? "ルール" : "このプロジェクトのルール"}
      description={
        projectId === undefined
          ? "すべてのプロジェクトのタスクで、上から順に動きます。各プロジェクトのルールより先に動きます。ルールが起こした変更では、ほかのルールは動きません"
          : "ルールが起こした変更では、ほかのルールは動きません"
      }
      action={
        canEdit && (
          <Button variant="secondary" size="sm" onClick={onCreate}>
            <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
            ルールを追加
          </Button>
        )
      }
    >
      {projectId !== undefined && (
        <p className="m-0 text-xs text-ink-sub">
          <a href={settingsHref} onClick={(e) => spaClick(e, onNavigate)} className="text-accent-hover underline">
            ワークスペースのルール
          </a>
          が先に動きます
        </p>
      )}
      {content}
      {runsOf !== null && (
        <RunLogDialog
          workspaceId={workspaceId}
          rule={runsOf}
          onClose={() => setRunsOf(null)}
          onNavigate={(href) => {
            setRunsOf(null);
            onNavigate(href);
          }}
        />
      )}
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="ルールを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={mutations.remove.isPending}
              onClick={() => deleting && mutations.remove.mutate(deleting.id, { onSettled: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">{deleting?.name} を削除します。実行の記録も見られなくなります</p>
      </Dialog>
    </SettingsSection>
  );
}

// 1 つのルールの行: 有効の切り替え(名前がその名札)・壊れている印・実行の記録・メニュー、下にトリガーと条件とアクションの文
function RuleRow({
  rule,
  lookups,
  onToggle,
  onShowRuns,
  onEdit,
  onDelete,
}: {
  rule: Rule;
  lookups: RuleLookups;
  onToggle: (enabled: boolean) => void;
  onShowRuns: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const problems = rule.problems.map(problemText).join("。");
  const conditions = rule.conditions.map((c) => describeCondition(c, lookups));
  return (
    <>
      {rule.canEdit ? (
        <Switch checked={rule.enabled} onCheckedChange={onToggle} label={rule.name} className="min-w-0" />
      ) : (
        <span className="min-w-0 truncate text-ui">{rule.name}</span>
      )}
      {!rule.canEdit && !rule.enabled && <Chip>無効</Chip>}
      {rule.problems.length > 0 && (
        // ツールチップ(title)と読み上げの両方で理由を伝える
        <span title={problems} className="inline-flex">
          <Chip className="border-warning/40 text-warning-ink">
            <TriangleAlert aria-hidden="true" className="size-3" strokeWidth={2} />
            動いていません
          </Chip>
          <span className="sr-only">{problems}</span>
        </span>
      )}
      <span className="flex-1" />
      <IconButton
        size="sm"
        label={`${rule.name} の実行の記録`}
        onClick={onShowRuns}
        icon={<History aria-hidden="true" className="size-3.5" strokeWidth={2} />}
      />
      {rule.canEdit && (
        <Menu
          trigger={
            <IconButton
              size="sm"
              label={`${rule.name} のメニュー`}
              icon={<Ellipsis aria-hidden="true" className="size-4" strokeWidth={2} />}
            />
          }
          items={[
            { label: "編集", onSelect: onEdit },
            { label: "削除", danger: true, onSelect: onDelete },
          ]}
        />
      )}
      <div className="flex w-full flex-col gap-0.5 pb-1 text-xs text-ink-sub">
        <span>いつ: {describeTrigger(rule.trigger, lookups)}</span>
        {conditions.length > 0 && <span>条件: {conditions.join("、かつ ")}</span>}
        <span>する: {rule.actions.map((a) => describeAction(a, lookups)).join("、")}</span>
      </div>
    </>
  );
}

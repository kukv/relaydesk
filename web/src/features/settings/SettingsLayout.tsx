import { useState } from "react";
import { SettingsNav, type SettingsNavItem } from "../../ui/Settings";
import { RuleEditorDialog } from "../rules/RuleEditorDialog";
import { RuleList } from "../rules/RuleList";
import type { Rule } from "../rules/useRules";
import { useMyRole } from "../workspace/useMembers";
import { useWorkspace } from "../workspace/useWorkspaces";
import { AgentsPage } from "./AgentsPage";
import { GeneralSection } from "./GeneralSection";
import { GithubSection } from "./GithubSection";
import { LabelsSection } from "./LabelsSection";
import { MembersSection } from "./MembersSection";
import { PropertiesSection } from "./PropertiesSection";
import { ServiceAccountsSection } from "./ServiceAccountsSection";
import { StatusesSection } from "./StatusesSection";
import { TeamsPage } from "./TeamsPage";
import { UsageSection } from "./UsageSection";
import { useGithubIntegration } from "./useSettings";

/**
 * URL の `$section` に書ける節。チームとエージェントも設定の枠の中(サブメニューを残したまま)に出す。
 */
export const settingsSections = [
  "general",
  "members",
  "teams",
  "statuses",
  "labels",
  "properties",
  "agents",
  "service-accounts",
  "usage",
  "rules",
  "github",
] as const;
export type SettingsSectionKey = (typeof settingsSections)[number];

export function isSettingsSection(s: string): s is SettingsSectionKey {
  return (settingsSections as readonly string[]).includes(s);
}

// GitHub 連携は、有効と分かったときだけ出す(無効・読み込み中・失敗では出さない)
function navItems(workspaceId: string, github: boolean): SettingsNavItem[] {
  const base = `/w/${workspaceId}`;
  const items: SettingsNavItem[] = [
    { value: "general", label: "一般", href: `${base}/settings/general` },
    { value: "members", label: "メンバー", href: `${base}/settings/members` },
    { value: "teams", label: "チーム", href: `${base}/settings/teams` },
    { value: "statuses", label: "ステータス", href: `${base}/settings/statuses` },
    { value: "labels", label: "ラベル", href: `${base}/settings/labels` },
    { value: "properties", label: "カスタムプロパティ", href: `${base}/settings/properties` },
    { value: "agents", label: "エージェント", href: `${base}/settings/agents` },
    { value: "service-accounts", label: "サービスアカウント", href: `${base}/settings/service-accounts` },
    { value: "usage", label: "使用量", href: `${base}/settings/usage` },
    { value: "rules", label: "ルール", href: `${base}/settings/rules` },
    { value: "github", label: "GitHub 連携", href: `${base}/settings/github` },
  ];
  return github ? items : items.filter((item) => item.value !== "github");
}

/**
 * ワークスペースの設定(見本 A-settings): 見出し・左の項目・選んだ節。
 * 操作を出すのは admin だけ(権限の表)。他の人には値を読むだけで出す。
 */
export function SettingsLayout({
  workspaceId,
  section,
  onNavigate,
}: {
  workspaceId: string;
  section: SettingsSectionKey;
  onNavigate: (href: string) => void;
}) {
  const workspace = useWorkspace(workspaceId).data;
  const canEdit = useMyRole(workspaceId) === "admin";
  const github = useGithubIntegration(workspaceId).data?.enabled === true;
  return (
    <div className="flex flex-col gap-5 p-4 min-[840px]:p-6">
      <header className="flex flex-col gap-1">
        <span className="text-xs text-ink-sub">{workspace?.name ?? ""} / 設定</span>
        <h1 className="m-0 text-lg font-semibold">ワークスペース設定</h1>
      </header>
      <div className="flex flex-col gap-6 min-[840px]:flex-row">
        <SettingsNav
          label="設定の項目"
          items={navItems(workspaceId, github)}
          value={section}
          onSelect={(item) => onNavigate(item.href)}
        />
        <div className="flex min-w-0 max-w-3xl flex-1 flex-col gap-8">
          {section === "general" && <GeneralSection workspaceId={workspaceId} canEdit={canEdit} />}
          {section === "members" && <MembersSection workspaceId={workspaceId} canEdit={canEdit} />}
          {section === "teams" && <TeamsPage workspaceId={workspaceId} embedded />}
          {section === "statuses" && <StatusesSection workspaceId={workspaceId} canEdit={canEdit} />}
          {section === "labels" && <LabelsSection workspaceId={workspaceId} canEdit={canEdit} />}
          {section === "properties" && <PropertiesSection workspaceId={workspaceId} canEdit={canEdit} />}
          {section === "agents" && <AgentsPage workspaceId={workspaceId} embedded onNavigate={onNavigate} />}
          {section === "service-accounts" && <ServiceAccountsSection workspaceId={workspaceId} canEdit={canEdit} />}
          {section === "usage" && <UsageSection workspaceId={workspaceId} onNavigate={onNavigate} />}
          {section === "rules" && <RulesSection workspaceId={workspaceId} canEdit={canEdit} onNavigate={onNavigate} />}
          {section === "github" && <GithubSection workspaceId={workspaceId} />}
        </div>
      </div>
    </div>
  );
}

// ワークスペースのルールの一覧と、作成・編集のダイアログ
function RulesSection({
  workspaceId,
  canEdit,
  onNavigate,
}: {
  workspaceId: string;
  canEdit: boolean;
  onNavigate: (href: string) => void;
}) {
  // null は閉じている。rule が無ければ作成
  const [editing, setEditing] = useState<{ rule?: Rule } | null>(null);
  return (
    <>
      <RuleList
        workspaceId={workspaceId}
        canEdit={canEdit}
        onCreate={() => setEditing({})}
        onEdit={(rule) => setEditing({ rule })}
        onNavigate={onNavigate}
      />
      <RuleEditorDialog
        workspaceId={workspaceId}
        rule={editing?.rule}
        open={editing !== null}
        onOpenChange={(open) => !open && setEditing(null)}
      />
    </>
  );
}

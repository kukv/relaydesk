import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Lock, Plus } from "lucide-react";
import { useState } from "react";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Button } from "../../ui/Button";
import { Chip } from "../../ui/Chip";
import { ErrorState } from "../../ui/ErrorState";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { failedMessage, useGithubRepositories, type GitHubRepository } from "../settings/useSettings";

type ProjectRepository = components["schemas"]["ProjectRepository"];
type Choice = components["schemas"]["ProjectRepositoryChoice"];

const choices = (linked: ProjectRepository[]): Choice[] =>
  linked.map((l) => ({ id: l.repository.id, isDefault: l.isDefault }));

// 紐づけは全体を置き換える。空でなければ既定はちょうど 1 つにする
export function addRepository(linked: ProjectRepository[], id: number): Choice[] {
  return [...choices(linked), { id, isDefault: linked.length === 0 }];
}

export function makeDefault(linked: ProjectRepository[], id: number): Choice[] {
  return choices(linked).map((c) => ({ id: c.id, isDefault: c.id === id }));
}

// 既定を外したら、残りの先頭を既定にする
export function removeRepository(linked: ProjectRepository[], id: number): Choice[] {
  const rest = choices(linked).filter((c) => c.id !== id);
  if (rest.length > 0 && !rest.some((c) => c.isDefault)) {
    rest[0] = { ...rest[0], isDefault: true };
  }
  return rest;
}

/** プロジェクトに紐づけた GitHub のリポジトリ。変えられるのはオーナーと管理者(API の canEdit)。 */
export function RepositoriesSection({ workspaceId, projectId }: { workspaceId: string; projectId: string }) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const queryKey = ["project-repositories", workspaceId, projectId];
  const linked = useQuery({
    queryKey,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/repositories", {
        params: { path: { workspaceId, projectId } },
      });
      if (data === undefined) {
        throw new Error("empty project repositories response");
      }
      return data;
    },
  });
  const canEdit = linked.data?.canEdit === true;
  const repositories = useGithubRepositories(workspaceId, canEdit);
  const put = useMutation({
    mutationFn: async (next: Choice[]) => {
      const { data } = await api.PUT("/api/workspaces/{workspaceId}/projects/{projectId}/repositories", {
        params: { path: { workspaceId, projectId } },
        body: { repositories: next },
      });
      return data;
    },
    onSuccess: async (data) => {
      if (data !== undefined) {
        queryClient.setQueryData(queryKey, data);
      }
      await queryClient.invalidateQueries({ queryKey });
    },
    onError: (error) => showNotice(failedMessage(error, "リポジトリの紐づけを変えられませんでした", "")),
  });
  const [adding, setAdding] = useState(false);

  if (linked.isError && linked.data === undefined) {
    return (
      <SettingsSection title="リポジトリ">
        <ErrorState
          message="リポジトリを読み込めませんでした"
          onRetry={() => void linked.refetch()}
          retrying={linked.isFetching}
        />
      </SettingsSection>
    );
  }
  if (linked.data === undefined) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  const current = linked.data.repositories;
  const linkedIds = new Set(current.map((l) => l.repository.id));
  const candidates = (repositories.data ?? []).filter((r) => !linkedIds.has(r.id));
  const noRepositories = repositories.data?.length === 0;

  return (
    <SettingsSection
      title="リポジトリ"
      description={canEdit && noRepositories ? "GitHub 連携でリポジトリを追加してください" : undefined}
      action={
        canEdit && (
          <Popover
            label="リポジトリを追加"
            open={adding}
            onOpenChange={setAdding}
            trigger={
              <Button variant="secondary" disabled={candidates.length === 0 || put.isPending}>
                <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
                リポジトリを追加
              </Button>
            }
          >
            <Picker<GitHubRepository>
              items={candidates}
              getKey={(r) => String(r.id)}
              getLabel={(r) => r.fullName}
              renderItem={(r) => <RepositoryName repository={r} />}
              selected={[]}
              onChange={([key]) => {
                const r = candidates.find((c) => String(c.id) === key);
                if (r === undefined) return;
                setAdding(false);
                put.mutate(addRepository(current, r.id));
              }}
              placeholder="リポジトリを探す"
            />
          </Popover>
        )
      }
    >
      {current.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">紐づけたリポジトリはありません</p>
      ) : (
        <RowList label="紐づけたリポジトリ">
          {current.map(({ repository, isDefault }) => (
            <RowItem key={repository.id}>
              <RepositoryName repository={repository} />
              {isDefault && <Chip tone="accent">既定</Chip>}
              {canEdit && !isDefault && (
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={put.isPending}
                  onClick={() => put.mutate(makeDefault(current, repository.id))}
                >
                  既定にする
                </Button>
              )}
              {canEdit && (
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={put.isPending}
                  onClick={() => put.mutate(removeRepository(current, repository.id))}
                >
                  外す
                </Button>
              )}
            </RowItem>
          ))}
        </RowList>
      )}
    </SettingsSection>
  );
}

function RepositoryName({ repository }: { repository: GitHubRepository }) {
  return (
    <span className="flex min-w-0 flex-1 items-center gap-1.5">
      <span className="truncate">{repository.fullName}</span>
      {repository.private && <Lock aria-hidden="true" className="size-3 shrink-0 text-ink-sub" strokeWidth={2} />}
    </span>
  );
}

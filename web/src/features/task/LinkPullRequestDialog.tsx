import { useMutation } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { TextField } from "../../ui/TextField";
import type { Task } from "../tasks/view";
import { pullRequestFailedMessage } from "./PullRequestsSection";
import { useInvalidatePullRequests } from "./useTask";

const badURL = "この URL の PR を紐づけられません。GitHub App を入れたアカウントの PR の URL を入れてください";

// PR の URL を入れて紐づけるダイアログ。400 は入力欄の下に文を出し、入力を残す(送信中に閉じていたら通知で出す)
export function LinkPullRequestDialog({
  workspaceId,
  task,
  onClose,
}: {
  workspaceId: string;
  task: Task;
  onClose: () => void;
}) {
  const { api } = useApp();
  const formId = useId();
  const [url, setUrl] = useState("");
  const { refetchList, invalidate } = useInvalidatePullRequests(workspaceId, task);

  // 閉じた後に届いた 400 には出す欄が無い
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const link = useMutation({
    mutationFn: async (url: string) => {
      await api.POST("/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests", {
        params: { path: { workspaceId, taskId: task.id } },
        body: { url },
      });
    },
    // 取り直しを待たない(mutate の側の onSuccess で閉じるのが遅れる)
    onSuccess: () => void invalidate(),
    onError: (error) => {
      refetchList();
      if (!(error instanceof ApiError && error.status === 400)) showNotice(pullRequestFailedMessage(error));
      // 開いている間の 400 は入力欄に出す
      else if (!mounted.current) showNotice(badURL);
    },
  });
  const error = link.error instanceof ApiError && link.error.status === 400 ? badURL : undefined;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    // mutate の側の onSuccess は閉じた後には呼ばれないので、後から開いた別のダイアログを閉じない
    if (url.trim() !== "" && !link.isPending) link.mutate(url.trim(), { onSuccess: onClose });
  };
  return (
    <Dialog
      open
      onOpenChange={onClose}
      title="PR を紐づける"
      footer={
        <Button type="submit" form={formId} variant="primary" loading={link.isPending} disabled={url.trim() === ""}>
          紐づける
        </Button>
      }
    >
      <form id={formId} onSubmit={submit}>
        <TextField
          label="PR の URL"
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          placeholder="https://github.com/owner/repo/pull/1"
          error={error}
          data-autofocus
        />
      </form>
    </Dialog>
  );
}

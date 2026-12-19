import { Copy, GitBranch } from "lucide-react";
import { copyText as copy } from "../../app/clipboard";
import { IconButton } from "../../ui/IconButton";
import { branchName } from "./branchName";

// タスクのキーの隣に置く、キーとブランチ名のコピーのボタン。結果は通知で知らせる
export function CopyKeyButtons({ taskKey, title }: { taskKey: string; title: string }) {
  return (
    <>
      <IconButton
        size="sm"
        label="キーをコピー"
        className="max-[839px]:size-11"
        onClick={() => void copy(taskKey)}
        icon={<Copy aria-hidden="true" className="size-3.5" strokeWidth={2} />}
      />
      <IconButton
        size="sm"
        label="ブランチ名をコピー"
        className="max-[839px]:size-11"
        onClick={() => void copy(branchName(taskKey, title))}
        icon={<GitBranch aria-hidden="true" className="size-3.5" strokeWidth={2} />}
      />
    </>
  );
}

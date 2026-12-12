import { useState, type ReactNode } from "react";
import { useMyInvitations } from "../features/session/useMyInvitations";
import { useSession } from "../features/session/useSession";
import { activateTheme, getThemePref, setThemePref, type ThemePref } from "../theme/theme";
import { Menu, type MenuItem } from "../ui/Menu";

const themes: { value: ThemePref; label: string }[] = [
  { value: "light", label: "ライト" },
  { value: "dark", label: "ダーク" },
  { value: "system", label: "OS に従う" },
];

/**
 * アカウントのメニュー: テーマ / 招待(届いていれば件数)/ システム管理(システム管理者だけ)/ サインアウト。
 * 広い画面はサイドメニューの下、スマホは上部の帯に置く(押すボタンは置き場所が trigger で渡す)。
 */
export function AccountMenu({
  trigger,
  onNavigate,
  onSignOut,
}: {
  trigger: ReactNode;
  onNavigate: (href: string) => void;
  onSignOut: () => void;
}) {
  const me = useSession().data;
  const [theme, setTheme] = useState(getThemePref);
  // 所属があると / から招待の画面へは移らないので、ここを招待の入口にする
  const invitationCount = useMyInvitations().data?.length ?? 0;

  const chooseTheme = (p: ThemePref) => {
    setThemePref(p);
    activateTheme(p);
    setTheme(p);
  };
  const items: MenuItem[] = [
    ...themes.map((t) => ({ label: t.label, checked: theme === t.value, onSelect: () => chooseTheme(t.value) })),
    "separator",
    {
      label: invitationCount > 0 ? `招待(${invitationCount} 件)` : "招待",
      onSelect: () => onNavigate("/invitations"),
    },
    ...(me?.systemAdmin ? [{ label: "システム管理", onSelect: () => onNavigate("/admin") }] : []),
    { label: "サインアウト", onSelect: onSignOut },
  ];
  return <Menu trigger={trigger} items={items} />;
}

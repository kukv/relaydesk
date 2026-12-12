import { useState, type ReactNode } from "react";
import { useSession } from "../features/session/useSession";
import { activateTheme, getThemePref, setThemePref, type ThemePref } from "../theme/theme";
import { Menu, type MenuItem } from "../ui/Menu";

const themes: { value: ThemePref; label: string }[] = [
  { value: "light", label: "ライト" },
  { value: "dark", label: "ダーク" },
  { value: "system", label: "OS に従う" },
];

/**
 * アカウントのメニュー: テーマ / システム管理(システム管理者だけ)/ サインアウト。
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

  const chooseTheme = (p: ThemePref) => {
    setThemePref(p);
    activateTheme(p);
    setTheme(p);
  };
  const items: MenuItem[] = [
    ...themes.map((t) => ({ label: t.label, checked: theme === t.value, onSelect: () => chooseTheme(t.value) })),
    "separator",
    ...(me?.systemAdmin ? [{ label: "システム管理", onSelect: () => onNavigate("/admin") }] : []),
    { label: "サインアウト", onSelect: onSignOut },
  ];
  return <Menu trigger={trigger} items={items} />;
}

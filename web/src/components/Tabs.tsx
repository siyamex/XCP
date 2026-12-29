import { useNavigate, useRouterState } from "@tanstack/react-router";
import { createContext, useContext, useEffect, useState, type KeyboardEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "../lib/cn";

/** One tab: its id is its address (#id); cards are the anchors on it, so a link to page#card opens the right tab. */
export type Tab = { id: string; label: string; cards?: string[]; content: ReactNode };

/** The tab a hash belongs to: the tab itself, or the one with that card. */
export function tabFor(tabs: readonly Tab[], hash: string): string | undefined {
  return (tabs.find((x) => x.id === hash) ?? tabs.find((x) => x.cards?.includes(hash)))?.id;
}

const Nested = createContext(false);

/** Splits a long page into tabs. A tab loads when it is first opened and then keeps what was typed in it. Tabs inside a tab look lighter. */
export function Tabs({ tabs: given }: { tabs: (Tab | false | undefined)[] }) {
  const { t } = useTranslation();
  const nested = useContext(Nested);
  const navigate = useNavigate();
  const hash = useRouterState({ select: (s) => s.location.hash });
  const tabs = given.filter((x): x is Tab => !!x);
  const wanted = tabFor(tabs, hash);
  const [active, setActive] = useState(wanted ?? tabs[0]?.id);
  const [seen, setSeen] = useState<string[]>([]);
  useEffect(() => { if (wanted) setActive(wanted); }, [wanted, hash]);
  const current = tabs.some((x) => x.id === active) ? active : tabs[0]?.id;
  useEffect(() => { if (current) setSeen((s) => (s.includes(current) ? s : [...s, current])); }, [current]);
  useEffect(() => { document.getElementById(`tab-${current}`)?.scrollIntoView?.({ block: "nearest", inline: "nearest" }); }, [current]);

  const open = (id: string) => {
    setActive(id);
    void navigate({ to: ".", hash: id, search: true, replace: true, resetScroll: false, hashScrollIntoView: false });
  };
  const onKey = (e: KeyboardEvent) => {
    const i = tabs.findIndex((x) => x.id === current);
    const to = e.key === "ArrowRight" ? (i + 1) % tabs.length : e.key === "ArrowLeft" ? (i - 1 + tabs.length) % tabs.length : e.key === "Home" ? 0 : e.key === "End" ? tabs.length - 1 : -1;
    const next = tabs[to];
    if (!next) return;
    e.preventDefault();
    open(next.id);
    document.getElementById(`tab-${next.id}`)?.focus();
  };
  return (
    <Nested.Provider value>
    <div className="space-y-6">
      {tabs.length > 1 && (
        <div role="tablist" onKeyDown={onKey} className={cn("flex gap-1 overflow-x-auto", !nested && "border-b border-slate-200 dark:border-slate-800")}>
          {tabs.map((x) => (
            <button key={x.id} id={`tab-${x.id}`} type="button" role="tab" aria-selected={x.id === current} aria-controls={`panel-${x.id}`} tabIndex={x.id === current ? 0 : -1} onClick={() => open(x.id)}
              className={cn("shrink-0 whitespace-nowrap text-sm font-medium transition focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand",
                nested ? "rounded-full px-3 py-1.5" : "border-b-2 px-4 py-2.5",
                x.id === current ? (nested ? "bg-sky-50 text-brand dark:bg-slate-800" : "border-brand text-brand")
                  : "border-transparent text-slate-500 hover:border-slate-300 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-100")}>
              {x.label}
            </button>
          ))}
        </div>
      )}
      {tabs.filter((x) => x.id === current || seen.includes(x.id)).map((x) => (
        <div key={x.id} id={`panel-${x.id}`} role="tabpanel" aria-labelledby={`tab-${x.id}`} hidden={x.id !== current}>
          <div className="peer space-y-6">{x.content}</div>
          {/* Every card of the tab hid itself: the plan does not have them. */}
          <p className="hidden rounded-2xl border border-dashed border-slate-300 px-6 py-10 text-center text-sm text-slate-500 peer-empty:block dark:border-slate-700">{t("common.notInPlan")}</p>
        </div>
      ))}
    </div>
    </Nested.Provider>
  );
}

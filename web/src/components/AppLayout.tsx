import { Link, Navigate, Outlet, useNavigate, useRouterState } from "@tanstack/react-router";
import { ChevronDown, ChevronLeft, ExternalLink, LayoutGrid, LogOut, Menu, Monitor, Moon, Puzzle, Search, Sun, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { LanguagePicker } from "./LanguagePicker";
import { AccountSwitcher } from "./AccountSwitcher";
import { useLogout, useMe } from "../auth";
import { BrandFooter, BrandMark, useBranding } from "../branding";
import { cn } from "../lib/cn";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "../api/client";
import { usePrefs, useSavePrefs } from "../lib/prefs";
import { getTheme, setTheme, type Theme } from "../lib/theme";
import { allTools, currentPage, matches, navText, pageGroups } from "../nav/tools";
import { ToolIcon } from "./ToolIcon";
import { Button, Spinner } from "./ui";

/** After navigating to page#card, scroll to the card once it is on the page and mark it briefly. A #tab only opens the tab. */
function useScrollToHash(path: string, hash: string) {
  useEffect(() => {
    if (!hash) return;
    let tries = 0;
    const timer = window.setInterval(() => {
      const el = document.getElementById(`tab-${hash}`) ? null : document.getElementById(hash);
      if (!el && ++tries < 30) return;
      window.clearInterval(timer);
      if (!el) return;
      el.scrollIntoView({ behavior: "smooth", block: "start" });
      const box = el.closest("section, .rounded-lg, .rounded-xl") ?? el;
      box.classList.add("ring-2", "ring-sky-400", "ring-offset-2", "ring-offset-transparent");
      window.setTimeout(() => box.classList.remove("ring-2", "ring-sky-400", "ring-offset-2", "ring-offset-transparent"), 1800);
    }, 150);
    return () => window.clearInterval(timer);
  }, [path, hash]);
}

export function AppLayout() {
  const { t } = useTranslation();
  const me = useMe();
  const logout = useLogout();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const hash = useRouterState({ select: (s) => s.location.hash });
  const [theme, setThemeState] = useState<Theme>(getTheme());
  const prefs = usePrefs(!!me.data);
  const savePrefs = useSavePrefs();
  useEffect(() => { if (prefs.data) setThemeState(prefs.data.preferences.theme as Theme); }, [prefs.data]);
  const [menuOpen, setMenuOpen] = useState(false);
  // Hiding the sidebar on wide screens is remembered in this browser only.
  const [navHidden, setNavHidden] = useState(() => { try { return localStorage.getItem("xcp.nav.hidden") === "1"; } catch { return false; } });
  const hideNav = (h: boolean) => {
    setNavHidden(h);
    try { localStorage.setItem("xcp.nav.hidden", h ? "1" : "0"); } catch { /* private mode */ }
  };
  const [palette, setPalette] = useState(false);
  useScrollToHash(path, hash);
  useEffect(() => setMenuOpen(false), [path, hash]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName) || el.isContentEditable || !!el.closest?.(".xterm, .cm-editor");
      if (((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") || (e.key === "/" && !typing)) {
        e.preventDefault();
        setPalette(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  if (me.isPending) return <Spinner />;
  if (!me.data) return <Navigate to="/login" />;
  if ((me.data.must_change_password || me.data.mfa_enrollment_required) && path !== "/account/security") {
    return <Navigate to="/account/security" />;
  }
  const nextTheme: Record<Theme, Theme> = { system: "light", light: "dark", dark: "system" };
  const ThemeIcon = theme === "dark" ? Moon : theme === "light" ? Sun : Monitor;

  return (
    <div className="flex min-h-screen bg-white dark:bg-slate-900">
      {/* Sidebar: sticky on wide screens (and can be hidden there), a drawer on small ones. */}
      <div className={cn("fixed inset-0 z-30 bg-slate-950/50 backdrop-blur-sm md:hidden", menuOpen ? "block" : "hidden")} onClick={() => setMenuOpen(false)} aria-hidden="true" />
      <aside className={cn(
        "fixed inset-y-0 left-0 z-40 flex w-72 shrink-0 flex-col bg-nav text-slate-300 transition-transform md:sticky md:top-0 md:h-screen md:w-64 md:translate-x-0",
        menuOpen ? "translate-x-0" : "-translate-x-full",
        navHidden && "md:hidden",
      )}>
        <div className="flex items-center justify-between px-6 pb-5 pt-7 text-white">
          <BrandMark />
          <button type="button" className="rounded-full p-1 hover:bg-white/10 md:hidden" onClick={() => setMenuOpen(false)} aria-label={t("tools.closeMenu")}><X className="h-5 w-5" /></button>
        </div>
        <button type="button" onClick={() => hideNav(true)} title={t("tools.closeMenu")} aria-label={t("tools.closeMenu")}
          className="absolute -right-3.5 top-7 hidden h-7 w-7 items-center justify-center rounded-full bg-nav text-white ring-4 ring-white hover:bg-slate-700 md:flex dark:ring-slate-900">
          <ChevronLeft className="h-4 w-4" />
        </button>
        <SideNav role={me.data.role} permissions={me.data.sub_user ? me.data.permissions ?? [] : me.data.staff_areas} staff={!!me.data.staff_areas} features={me.data.features} path={path} />
        <Link to="/account/security" title={t("tools.myAccount")} className="m-3 flex items-center gap-3 rounded-2xl bg-white/5 p-3 ring-1 ring-white/10 hover:bg-white/10">
          <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-linear-to-br from-sky-300 to-blue-500 text-sm font-semibold uppercase text-white ring-2 ring-white/20">{me.data.username.slice(0, 1)}</span>
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-medium text-white">{me.data.username}</span>
            <span className="block truncate text-xs text-slate-400">{t("tools.myAccount")}</span>
          </span>
        </Link>
      </aside>

      <div className="flex min-w-0 flex-1 flex-col">
        {me.data.impersonator_id && (
          <div className="flex items-center justify-between gap-3 bg-amber-100 px-4 py-2 text-sm text-amber-900 dark:bg-amber-900/40 dark:text-amber-100">
            <span>{t("topbar.impersonating", { name: me.data.username })}</span>
            <Button variant="secondary" onClick={() => logout.mutate()} disabled={logout.isPending}>{t("topbar.endImpersonation")}</Button>
          </div>
        )}
        <header className="sticky top-0 z-20 flex items-center gap-3 bg-white/85 px-4 py-4 backdrop-blur md:px-8 dark:bg-slate-900/85">
          <button type="button" className={cn("rounded-full p-2 hover:bg-slate-100 dark:hover:bg-slate-800", !navHidden && "md:hidden")} title={t("tools.openMenu")} aria-label={t("tools.openMenu")}
            onClick={() => (window.matchMedia("(min-width: 48rem)").matches ? hideNav(false) : setMenuOpen(true))}>
            <Menu className="h-5 w-5" />
          </button>
          <button type="button" onClick={() => setPalette(true)}
            className="flex min-w-0 flex-1 items-center gap-2 rounded-full border border-slate-200 bg-slate-50 px-4 py-2 text-left text-sm text-slate-500 hover:bg-slate-100 sm:max-w-md dark:border-slate-700 dark:bg-slate-800/60 dark:hover:bg-slate-800">
            <Search className="h-4 w-4 shrink-0 text-sky-500" /><span className="flex-1 truncate">{t("tools.searchPages")}</span>
            <kbd className="hidden rounded-md border border-slate-300 px-1.5 text-[11px] sm:inline dark:border-slate-600">Ctrl K</kbd>
          </button>
          <span className="ml-auto" />
          <AccountSwitcher />
          <LanguagePicker />
          <button type="button" title={t(`topbar.theme.${theme}`)} aria-label={t(`topbar.theme.${theme}`)}
            className="rounded-full border border-slate-200 p-2 text-amber-500 hover:bg-slate-50 dark:border-slate-700 dark:text-sky-300 dark:hover:bg-slate-800"
            onClick={() => {
              const n = nextTheme[theme];
              setTheme(n);
              setThemeState(n);
              if (prefs.data) void savePrefs({ ...prefs.data.preferences, theme: n }).catch(() => undefined);
            }}>
            <ThemeIcon className="h-5 w-5" />
          </button>
          <Button variant="secondary" onClick={() => logout.mutate()} disabled={logout.isPending} title={t("topbar.logout")}>
            <LogOut className="h-4 w-4 text-rose-500" /><span className="hidden sm:inline">{t("topbar.logout")}</span>
          </Button>
        </header>
        <main className="mx-auto w-full max-w-7xl flex-1 px-4 pb-6 md:px-8 md:pb-8">
          <Outlet />
        </main>
        <BrandFooter />
      </div>
      {palette && <CommandPalette role={me.data.role} permissions={me.data.sub_user ? me.data.permissions ?? [] : me.data.staff_areas} staff={!!me.data.staff_areas} features={me.data.features} onClose={() => setPalette(false)} />}
    </div>
  );
}

/** The sidebar: home, then each section with its pages; the section of the current page is open. */
function SideNav({ role, permissions, staff, features, path }: { role: string; permissions?: string[]; staff: boolean; features?: string[]; path: string }) {
  const { t } = useTranslation();
  const groups = pageGroups(role, permissions, staff, features);
  const page = currentPage(groups.flatMap((g) => g.pages.map((p) => p.to)), path);
  const branding = useBranding().data;
  const links = branding?.links ?? [];
  const plugins = useQuery({ queryKey: ["my-plugins"], queryFn: () => unwrap(api.GET("/me/plugins")), staleTime: 60_000, retry: false }).data?.items ?? [];
  const help = branding?.help_url ? `${branding.help_url}/${path.replace(/^\/+|\/+$/g, "").replace(/\//g, "-") || "index"}` : "";
  const current = groups.find((g) => g.pages.some((x) => x.to === page))?.key;
  const [open, setOpen] = useState<string[]>(current ? [current] : []);
  useEffect(() => {
    if (current) setOpen((o) => (o.includes(current) ? o : [...o, current]));
  }, [current]);
  return (
    <nav className="nav-scroll flex-1 space-y-1 overflow-y-auto px-3 pb-4" aria-label={t("tools.navigation")}>
      <Link to="/" className="flex items-center gap-3 rounded-2xl px-2.5 py-2 text-sm text-slate-300 hover:bg-white/5"
        activeProps={{ className: "bg-white/10 font-medium text-white" }} activeOptions={{ exact: true, includeHash: false }}>
        <ToolIcon icon={LayoutGrid} color="blue" size="sm" onNav />{t("tools.home")}
      </Link>
      {groups.map((g) => {
        const isOpen = open.includes(g.key);
        // A section with one page is that page.
        if (g.pages.length === 1) {
          const p = g.pages[0]!;
          return (
            <Link key={g.key} to={p.to} aria-current={p.to === page ? "page" : undefined}
              className={cn("flex items-center gap-3 rounded-2xl px-2.5 py-2 text-sm font-medium hover:bg-white/5", p.to === page ? "bg-white/10 text-white" : "text-slate-300")}>
              <ToolIcon icon={g.icon} color={g.color} size="sm" onNav />{t(`tools.groups.${g.key}`)}
            </Link>
          );
        }
        return (
          <div key={g.key}>
            <button type="button" onClick={() => setOpen(isOpen ? open.filter((x) => x !== g.key) : [...open, g.key])} aria-expanded={isOpen}
              className={cn("flex w-full items-center gap-3 rounded-2xl px-2.5 py-2 text-left text-sm hover:bg-white/5", g.key === current && "bg-white/10")}>
              <ToolIcon icon={g.icon} color={g.color} size="sm" onNav />
              <span className={cn("flex-1 font-medium", g.key === current ? "text-white" : "text-slate-300")}>{t(`tools.groups.${g.key}`)}</span>
              <ChevronDown className={cn("h-4 w-4 text-slate-500 transition", isOpen && "rotate-180")} />
            </button>
            {isOpen && (
              <div className="mb-1 ml-6 mt-1 space-y-0.5 border-l border-white/10 pl-3">
                {g.pages.map((x) => (
                  <Link key={x.to} to={x.to} aria-current={x.to === page ? "page" : undefined}
                    className={cn("flex items-center gap-2.5 rounded-xl px-2.5 py-1.5 text-[13px] text-slate-400 hover:bg-white/5 hover:text-white", x.to === page && "bg-white/10 font-medium text-white")}>
                    <x.icon className={cn("h-4 w-4 shrink-0", navText[x.color])} strokeWidth={1.9} />{t(`tools.items.${x.label}`)}
                  </Link>
                ))}
              </div>
            )}
          </div>
        );
      })}
      {plugins.length > 0 && (
        <div className="mt-3 border-t border-white/10 pt-3">
          <div className="px-2 pb-1 text-xs font-semibold uppercase tracking-wide text-slate-500">{t("plugins.menu")}</div>
          {plugins.map((m) => (
            <Link key={m.plugin_id + m.index} to="/plugin/$pluginId/$index" params={{ pluginId: m.plugin_id, index: String(m.index) }}
              className="flex items-center gap-2.5 rounded-xl px-2.5 py-1.5 text-[13px] text-slate-400 hover:bg-white/5 hover:text-white">
              <Puzzle className="h-4 w-4 shrink-0 text-violet-300" />{m.label}
            </Link>
          ))}
        </div>
      )}
      {(links.length > 0 || help) && (
        <div className="mt-3 border-t border-white/10 pt-3">
          <div className="px-2 pb-1 text-xs font-semibold uppercase tracking-wide text-slate-500">{t("tools.links")}</div>
          {help && (
            <a href={help} target="_blank" rel="noopener noreferrer" data-testid="help-link"
              className="flex items-center gap-2.5 rounded-xl px-2.5 py-1.5 text-[13px] text-slate-400 hover:bg-white/5 hover:text-white">
              <ExternalLink className="h-4 w-4 shrink-0 text-sky-300" />{t("tools.help")}
            </a>
          )}
          {links.map((l) => (
            <a key={l.label + l.url} href={l.url} target="_blank" rel="noopener noreferrer"
              className="flex items-center gap-2.5 rounded-xl px-2.5 py-1.5 text-[13px] text-slate-400 hover:bg-white/5 hover:text-white">
              <ExternalLink className="h-4 w-4 shrink-0 text-sky-300" />{l.label}
            </a>
          ))}
        </div>
      )}
    </nav>
  );
}

/** Ctrl+K: find any tool by name or keyword and go there. */
function CommandPalette({ role, permissions, staff, features, onClose }: { role: string; permissions?: string[]; staff: boolean; features?: string[]; onClose: () => void }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [q, setQ] = useState("");
  const [sel, setSel] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const items = useMemo(
    () => allTools(role, permissions, staff, features).filter((x) => matches(x, t(`tools.items.${x.key}`), t(`tools.groups.${x.group}`), q)).slice(0, 12),
    [role, permissions, staff, features, q, t],
  );
  const [debounced, setDebounced] = useState("");
  useEffect(() => { const id = setTimeout(() => setDebounced(q.trim()), 200); return () => clearTimeout(id); }, [q]);
  const found = useQuery({
    queryKey: ["search", debounced], enabled: debounced.length >= 2 && !permissions, staleTime: 30_000,
    queryFn: () => unwrap(api.GET("/search", { params: { query: { q: debounced } } })),
  });
  const hits = debounced.length >= 2 ? (found.data?.items ?? []) : [];
  const total = items.length + hits.length;
  useEffect(() => input.current?.focus(), []);
  useEffect(() => setSel(0), [q]);
  const go = (i: number) => {
    if (i < items.length) {
      const x = items[i];
      onClose();
      if (x) void navigate({ to: x.to, hash: x.hash });
      return;
    }
    const h = hits[i - items.length];
    if (!h) return;
    onClose();
    void navigate({ to: h.to, hash: h.hash });
  };
  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center bg-slate-950/50 p-4 pt-[12vh] backdrop-blur-sm" onClick={onClose} role="presentation">
      <div role="dialog" aria-modal="true" aria-label={t("tools.searchPages")} onClick={(e) => e.stopPropagation()}
        className="w-full max-w-xl overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl dark:border-slate-700 dark:bg-slate-900">
        <div className="flex items-center gap-2 border-b border-slate-200 px-4 dark:border-slate-700">
          <Search className="h-5 w-5 text-slate-400" />
          <input ref={input} value={q} onChange={(e) => setQ(e.target.value)} placeholder={t("tools.searchHint")} aria-label={t("tools.search")}
            onKeyDown={(e) => {
              if (e.key === "Escape") onClose();
              else if (e.key === "ArrowDown") { e.preventDefault(); setSel((s) => Math.min(s + 1, total - 1)); }
              else if (e.key === "ArrowUp") { e.preventDefault(); setSel((s) => Math.max(s - 1, 0)); }
              else if (e.key === "Enter") go(sel);
            }}
            className="w-full bg-transparent py-3.5 text-sm outline-none" />
          <kbd className="rounded border border-slate-300 px-1.5 text-[11px] text-slate-500 dark:border-slate-600">Esc</kbd>
        </div>
        <ul className="max-h-[50vh] overflow-y-auto p-2" role="listbox">
          {items.map((x, i) => (
            <li key={x.group + x.key} role="option" aria-selected={i === sel}>
              <button type="button" onMouseEnter={() => setSel(i)} onClick={() => go(i)}
                className={cn("flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left", i === sel && "bg-sky-50 dark:bg-slate-800")}>
                <ToolIcon icon={x.icon} color={x.color} size="md" />
                <span className="flex-1 text-sm font-medium">{t(`tools.items.${x.key}`)}</span>
                <span className="text-xs text-slate-400">{t(`tools.groups.${x.group}`)}</span>
              </button>
            </li>
          ))}
          {hits.length > 0 && <li className="px-3 pb-1 pt-3 text-xs font-semibold uppercase tracking-wide text-slate-400">{t("tools.found")}</li>}
          {hits.map((h, j) => {
            const i = items.length + j;
            return (
              <li key={h.kind + h.label + j} role="option" aria-selected={i === sel}>
                <button type="button" onMouseEnter={() => setSel(i)} onClick={() => go(i)}
                  className={cn("flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left", i === sel && "bg-sky-50 dark:bg-slate-800")}>
                  <span className="w-20 shrink-0 text-xs text-slate-400">{t(`tools.kinds.${h.kind}`)}</span>
                  <span className="flex-1 truncate text-sm font-medium">{h.label}</span>
                  {h.detail && <span className="max-w-[40%] truncate text-xs text-slate-400">{h.detail}</span>}
                </button>
              </li>
            );
          })}
          {total === 0 && <li className="px-3 py-6 text-center text-sm text-slate-500">{t("tools.noMatch", { q })}</li>}
        </ul>
      </div>
    </div>
  );
}

import { useQuery } from "@tanstack/react-query";
import { Link, useRouterState } from "@tanstack/react-router";
import { ChevronDown, LayoutGrid, LayoutDashboard, Lock, Search, ShieldCheck } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { ToolIcon } from "../components/ToolIcon";
import { Alert, Card, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { getTheme, setTheme, type Theme } from "../lib/theme";
import { matches, toolGroups, type Tool } from "../nav/tools";

const store = {
  get(k: string) {
    try { return localStorage.getItem(k); } catch { return null; }
  },
  set(k: string, v: string) {
    try { localStorage.setItem(k, v); } catch { /* private mode */ }
  },
};

/** One tile of the tools grid. */
export function ToolTile({ tool, label }: { tool: Tool; label: string }) {
  return (
    <Link
      to={tool.to}
      hash={tool.hash}
      className="group flex flex-col items-center gap-2 rounded-xl border border-transparent p-3 text-center transition sm:flex-row sm:gap-3 sm:text-left hover:-translate-y-0.5 hover:border-slate-200 hover:bg-slate-50 hover:shadow-sm focus-visible:outline-2 focus-visible:outline-brand dark:hover:border-slate-700 dark:hover:bg-slate-800/60"
    >
      <ToolIcon icon={tool.icon} color={tool.color} size="lg" className="transition group-hover:scale-105" />
      <span className="text-sm font-medium text-slate-700 group-hover:text-brand dark:text-slate-200">{label}</span>
    </Link>
  );
}

/** The home page: every tool of the role in sections, a search, and the overview (dashboard). */
export function ToolsHome({ overview, notices }: { overview: ReactNode; notices: ReactNode }) {
  const { t } = useTranslation();
  const { data: me } = useMe();
  const [q, setQ] = useState("");
  const [view, setView] = useState<"tools" | "overview">(() => (window.location.hash === "#overview" || store.get("xcp.home.view") === "overview" ? "overview" : "tools"));
  const [closed, setClosed] = useState<string[]>(() => (store.get("xcp.home.closed") ?? "").split(",").filter(Boolean));
  const search = useRef<HTMLInputElement>(null);
  const hash = useRouterState({ select: (s) => s.location.hash });
  useEffect(() => {
    if (hash === "overview") setView("overview");
  }, [hash]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (e.key === "/" && !/^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName) && !el.isContentEditable) {
        e.preventDefault();
        setView("tools");
        search.current?.focus();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const choose = (v: "tools" | "overview") => { setView(v); store.set("xcp.home.view", v); };
  const toggle = (g: string) => {
    const next = closed.includes(g) ? closed.filter((x) => x !== g) : [...closed, g];
    setClosed(next);
    store.set("xcp.home.closed", next.join(","));
  };
  const sub = me?.sub_user ? me.permissions ?? [] : me?.staff_areas; // a sub-user or a staff login has the tools it was given, not the overview
  const groups = toolGroups(me?.role, sub, !!me?.staff_areas).map((g) => ({
    ...g,
    tools: g.tools.filter((tool) => matches(tool, t(`tools.items.${tool.key}`), t(`tools.groups.${g.key}`), q)),
  })).filter((g) => g.tools.length > 0);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-2xl font-bold">{t("dashboard.welcome", { name: me?.username })}</h1>
        {!sub && <div className="inline-flex rounded-lg border border-slate-200 bg-white p-1 dark:border-slate-800 dark:bg-slate-900" role="tablist">
          {([["tools", LayoutGrid], ["overview", LayoutDashboard]] as const).map(([v, Icon]) => (
            <button key={v} type="button" role="tab" aria-selected={view === v} onClick={() => choose(v)}
              className={cn("inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-sm font-medium", view === v ? "bg-brand text-brand-foreground" : "text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800")}>
              <Icon className="h-4 w-4" />{t(`tools.view.${v}`)}
            </button>
          ))}
        </div>}
      </div>
      {notices}
      {view === "overview" && !sub ? overview : (
        <div className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_18rem]">
          <div className="space-y-4">
            <div className="relative">
              <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
              <input ref={search} type="search" value={q} onChange={(e) => setQ(e.target.value)} aria-label={t("tools.search")}
                placeholder={t("tools.searchHint")}
                className="w-full rounded-lg border border-slate-300 bg-white py-2.5 pl-9 pr-12 text-sm shadow-xs focus:border-brand focus:outline-2 focus:outline-brand/30 dark:border-slate-700 dark:bg-slate-900" />
              <kbd className="absolute right-3 top-1/2 -translate-y-1/2 rounded border border-slate-300 px-1.5 text-xs text-slate-500 dark:border-slate-700">/</kbd>
            </div>
            {groups.length === 0 && <Card><p className="text-center text-sm text-slate-500">{t("tools.noMatch", { q })}</p></Card>}
            {groups.map((g) => {
              const open = q !== "" || !closed.includes(g.key);
              return (
                <section key={g.key} className="overflow-hidden rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800 dark:bg-slate-900">
                  <button type="button" onClick={() => toggle(g.key)} aria-expanded={open}
                    className="flex w-full items-center gap-3 border-b border-slate-100 px-5 py-3.5 text-left hover:bg-slate-50 dark:border-slate-800 dark:hover:bg-slate-800/50">
                    <ToolIcon icon={g.icon} color={g.color} size="sm" />
                    <h2 className="flex-1 font-semibold">{t(`tools.groups.${g.key}`)}</h2>
                    <span className="text-xs text-slate-400">{g.tools.length}</span>
                    <ChevronDown className={cn("h-4 w-4 text-slate-400 transition", open && "rotate-180")} />
                  </button>
                  {open && (
                    <div className="grid grid-cols-2 gap-1 p-3 lg:grid-cols-3 2xl:grid-cols-4">
                      {g.tools.map((tool) => <ToolTile key={tool.key + (tool.hash ?? "")} tool={tool} label={t(`tools.items.${tool.key}`)} />)}
                    </div>
                  )}
                </section>
              );
            })}
          </div>
          <InfoPanel />
        </div>
      )}
    </div>
  );
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="border-t border-slate-100 px-5 py-3 first:border-t-0 dark:border-slate-800">
      <div className="text-xs font-medium uppercase tracking-wide text-slate-400">{label}</div>
      <div className="mt-1 break-words text-sm">{children}</div>
    </div>
  );
}

function uptime(s: number) {
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  return d > 0 ? `${d} d ${h} h` : `${h} h ${Math.floor((s % 3600) / 60)} min`;
}

/** General information next to the tools. */
function InfoPanel() {
  const { t } = useTranslation();
  const { data: me } = useMe();
  const [theme, setThemeState] = useState<Theme>(getTheme());
  const isUser = me?.role === "user" && !!me.account_id;
  const domains = useQuery({
    queryKey: ["accounts", me?.account_id, "domains"],
    queryFn: () => unwrap(api.GET("/accounts/{id}/domains", { params: { path: { id: me!.account_id! } } })),
    enabled: isUser,
  });
  const mail = useQuery({
    queryKey: ["mail", me?.account_id],
    queryFn: () => unwrap(api.GET("/accounts/{id}/mail", { params: { path: { id: me!.account_id! } } })),
    enabled: isUser, retry: false,
  });
  const server = useQuery({ queryKey: ["server-status"], queryFn: () => unwrap(api.GET("/server/status")), enabled: me?.role === "admin" });
  const accounts = useQuery({ queryKey: ["accounts", "", "", ""], queryFn: () => unwrap(api.GET("/accounts")), enabled: me?.role === "admin" || me?.role === "reseller" });
  if (!me) return null;
  const primary = domains.data?.items.find((d) => d.kind === "primary") ?? domains.data?.items[0];
  const secure = me.totp_enabled || me.passkeys;
  return (
    <aside className="h-fit overflow-hidden rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800 dark:bg-slate-900">
      <h2 className="border-b border-slate-100 px-5 py-3.5 font-semibold dark:border-slate-800">{t("tools.info.title")}</h2>
      <Row label={t("tools.info.user")}>
        <span className="font-medium">{me.username}</span> <span className="rounded bg-slate-100 px-1.5 text-xs dark:bg-slate-800">{t(`role.${me.role}`)}</span>
      </Row>
      {isUser && (
        <>
          <Row label={t("tools.info.domain")}>
            {primary ? (
              <>
                <a href={`http://${primary.name}`} target="_blank" rel="noreferrer" className="font-medium text-blue-700 hover:underline dark:text-blue-400">{primary.name}</a>
                <Link to="/ssl" className="mt-2 flex items-center justify-center gap-1.5 rounded-md border border-slate-200 px-3 py-1.5 text-sm hover:bg-slate-50 dark:border-slate-700 dark:hover:bg-slate-800">
                  <Lock className="h-4 w-4 text-emerald-600" />{t("tools.info.ssl")}
                </Link>
              </>
            ) : domains.isPending ? <Spinner /> : "-"}
          </Row>
          <Row label={t("tools.info.home")}><span className="font-mono text-xs">/home/{me.username}</span></Row>
          {mail.data && <Row label={t("tools.info.mailServer")}><span className="font-mono text-xs">{mail.data.server}</span></Row>}
        </>
      )}
      {me.role === "admin" && server.data && (
        <>
          <Row label={t("tools.info.hostname")}><span className="font-mono text-xs">{server.data.hostname}</span></Row>
          <Row label={t("tools.info.system")}>{server.data.os}<div className="text-xs text-slate-500">{t("tools.info.uptime", { time: uptime(server.data.uptime_seconds) })}</div></Row>
          <Row label={t("tools.info.version")}>XCP {server.data.xcp_version}</Row>
        </>
      )}
      {(me.role === "admin" || me.role === "reseller") && accounts.data && (
        <Row label={t("tools.info.accounts")}><Link to="/accounts" className="font-medium text-blue-700 hover:underline dark:text-blue-400">{accounts.data.items.length}</Link></Row>
      )}
      <Row label={t("tools.info.security")}>
        {secure
          ? <span className="inline-flex items-center gap-1.5 text-emerald-700 dark:text-emerald-400"><ShieldCheck className="h-4 w-4" />{t("tools.info.secured")}</span>
          : <Link to="/account/security" hash="twofa" className="text-amber-700 hover:underline dark:text-amber-400">{t("tools.info.secure")}</Link>}
      </Row>
      <Row label={t("tools.info.theme")}>
        <select aria-label={t("tools.info.theme")} value={theme} onChange={(e) => { const v = e.target.value as Theme; setTheme(v); setThemeState(v); }}
          className="w-full rounded-md border border-slate-300 bg-white px-2 py-1.5 text-sm dark:border-slate-700 dark:bg-slate-900">
          {(["system", "light", "dark"] as const).map((v) => <option key={v} value={v}>{t(`tools.info.themes.${v}`)}</option>)}
        </select>
      </Row>
    </aside>
  );
}

/** A notice to secure the login, used above the tools and the overview. */
export function SecureNotice() {
  const { t } = useTranslation();
  const { data: me } = useMe();
  if (!me || me.totp_enabled || me.passkeys) return null;
  return (
    <Alert kind="info">
      {t("dashboard.enable2fa")}{" "}
      <Link to="/account/security" hash="twofa" className="font-medium underline">{t("dashboard.enable2faLink")}</Link>
    </Alert>
  );
}

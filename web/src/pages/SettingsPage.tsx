import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { GlobalIncludeCard, OverridesCard } from "./CustomDirectives";
import { HooksCard } from "./HooksCard";
import { LanguagesCard } from "./LanguagesCard";
import { LogRotationCard } from "./LogRotationCard";
import { PHPVersionsCard } from "./PHPVersionsCard";
import { WebServerCard } from "./WebServerCard";
import { SchedulesCard } from "./SchedulesCard";
import { fmtDateTime } from "../lib/format";

type Setup = components["schemas"]["ServerSetup"];
type SettingItem = components["schemas"]["SettingItem"];

const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Server settings for admins: setup, global settings, updates, reboot (ADM-SRV-01, 02, 05, 06, 08). */
export function SettingsPage() {
  const { t } = useTranslation();
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("settings.title")}</h1>
      <Tabs tabs={[
        { id: "setup", label: t("tabs.basics"), content: <><SetupCard /></> },
        { id: "global", label: t("tabs.preferences"), content: <><GlobalSettings /></> },
        { id: "hostnet", label: t("tabs.network"), cards: ["root"], content: <><HostNetCard /><RootAccessCard /></> },
        { id: "webserver", label: t("tabs.webServer"), cards: ["front", "includes", "overrides"], content: <><WebServerCard /><GlobalIncludeCard /><OverridesCard /></> },
        { id: "php", label: t("tabs.php"), cards: ["php-versions"], content: <><PHPVersionsCard /><PHPIniCard /></> },
        { id: "hooks", label: t("tabs.automation"), content: <><HooksCard /><SchedulesCard /></> },
        { id: "languages", label: t("tabs.languagesLogs"), cards: ["logs"], content: <><LanguagesCard /><LogRotationCard /></> },
        { id: "updates", label: t("tabs.updates"), content: <><UpdatesCard /><PowerCard /></> },
      ]} />
    </div>
  );
}

function SetupCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["server-setup"], queryFn: () => unwrap(api.GET("/server/setup")), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return <SetupForm initial={q.data} title={t(q.data.completed ? "settings.setup" : "settings.setupFirst")} />;
}

function SetupForm({ initial, title }: { initial: Setup; title: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [f, setF] = useState({
    hostname: initial.hostname, admin_email: initial.admin_email, timezone: initial.timezone,
    nameservers: initial.nameservers.join(", "), ipv4: initial.ipv4, ipv6: initial.ipv6,
  });
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/setup", {
      body: { ...f, nameservers: f.nameservers.split(/[\s,]+/).filter(Boolean) },
    })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["server-setup"] }),
  });
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => setF({ ...f, [k]: e.target.value });
  const hostChanged = f.hostname !== initial.hostname;
  return (
    <Card>
      <CardTitle>{title}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("settings.setupHint")}</p>
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
        <div className="grid gap-4 md:grid-cols-2">
          <Field id="su-host" label={t("settings.hostname")}><Input id="su-host" value={f.hostname} onChange={set("hostname")} /></Field>
          <Field id="su-email" label={t("settings.adminEmail")}><Input id="su-email" type="email" value={f.admin_email} onChange={set("admin_email")} /></Field>
          <Field id="su-tz" label={t("settings.timezone")}><Input id="su-tz" placeholder="Europe/Berlin" value={f.timezone} onChange={set("timezone")} /></Field>
          <Field id="su-ns" label={t("settings.nameservers")}><Input id="su-ns" placeholder="ns1.example.com, ns2.example.com" value={f.nameservers} onChange={set("nameservers")} /></Field>
          <Field id="su-ip4" label={t("settings.ipv4")}><Input id="su-ip4" value={f.ipv4} onChange={set("ipv4")} /></Field>
          <Field id="su-ip6" label={t("settings.ipv6")}><Input id="su-ip6" value={f.ipv6} onChange={set("ipv6")} /></Field>
        </div>
        {hostChanged && <Alert kind="info">{t("settings.hostnameHint")}</Alert>}
        <ErrorAlert error={save.error} />
        {save.isSuccess && <Alert kind="success">{t("common.saved")} {hostChanged ? <Link to="/ssl" className="underline">{t("settings.runAutoSsl")}</Link> : null}</Alert>}
        <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
      </form>
    </Card>
  );
}

function GlobalSettings() {
  const q = useQuery({ queryKey: ["server-settings"], queryFn: () => unwrap(api.GET("/server/settings")), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return <SettingsForm items={q.data.items} />;
}

const name = (key: string) => key.replace(/\./g, "_");

function SettingsForm({ items }: { items: SettingItem[] }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [search, setSearch] = useState("");
  const [edits, setEdits] = useState<Record<string, unknown>>({});
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/settings", { body: { values: edits } })),
    onSuccess: () => { setEdits({}); void qc.invalidateQueries({ queryKey: ["server-settings"] }); },
  });
  const q = search.trim().toLowerCase();
  const shown = items.filter((i) => !q || `${i.key} ${t(`settings.names.${name(i.key)}`)} ${t(`settings.hints.${name(i.key)}`)} ${t(`settings.groups.${i.group}`)}`.toLowerCase().includes(q));
  const valueOf = (i: SettingItem) => (i.key in edits ? edits[i.key] : i.value);
  return (
    <Card>
      <CardTitle id="global" className="scroll-mt-24">{t("settings.global")}</CardTitle>
      <Input aria-label={t("settings.search")} className="mb-4 max-w-sm" placeholder={t("settings.search")} value={search} onChange={(e) => setSearch(e.target.value)} />
      <div className="divide-y divide-slate-100 dark:divide-slate-800">
        {shown.map((i) => (
          <div key={i.key} className="grid items-center gap-2 py-3 md:grid-cols-[1fr_16rem]">
            <div>
              <label htmlFor={`s-${i.key}`} className="font-medium">{t(`settings.names.${name(i.key)}`)}</label>
              <span className="ml-2 text-xs text-slate-500">{t(`settings.groups.${i.group}`)}</span>
              <p className="text-xs text-slate-500">{t(`settings.hints.${name(i.key)}`)}</p>
            </div>
            {i.type === "bool" ? (
              <input id={`s-${i.key}`} type="checkbox" checked={valueOf(i) === true} onChange={(e) => setEdits({ ...edits, [i.key]: e.target.checked })} />
            ) : i.type === "enum" ? (
              <select id={`s-${i.key}`} className={selectClass} value={String(valueOf(i))} onChange={(e) => setEdits({ ...edits, [i.key]: e.target.value })}>
                {i.options.map((o) => <option key={o} value={o}>{o}</option>)}
              </select>
            ) : i.type === "int" ? (
              <Input id={`s-${i.key}`} type="number" min={i.min} max={i.max} value={Number(valueOf(i))} onChange={(e) => setEdits({ ...edits, [i.key]: Number(e.target.value) })} />
            ) : (
              <Input id={`s-${i.key}`} value={String(valueOf(i) ?? "")} onChange={(e) => setEdits({ ...edits, [i.key]: e.target.value })} />
            )}
          </div>
        ))}
        {shown.length === 0 && <p className="py-4 text-center text-sm text-slate-500">{t("settings.noMatch")}</p>}
      </div>
      <ErrorAlert error={save.error} />
      {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
      <div className="mt-4"><Button disabled={save.isPending || Object.keys(edits).length === 0} onClick={() => save.mutate()}>{t("common.save")}</Button></div>
    </Card>
  );
}

const list = (v: string) => v.split(/[\s,]+/).filter(Boolean);

/** Root's SSH keys and password (ADM-SRV-07); every change confirms the admin's own password first. */
function RootAccessCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const keys = useQuery({ queryKey: ["root-keys"], queryFn: () => unwrap(api.GET("/server/root/keys")) });
  const [mine, setMine] = useState("");
  const [key, setKey] = useState("");
  const [pw, setPw] = useState({ a: "", b: "" });
  const confirmed = async <T,>(f: () => Promise<T>) => {
    await unwrap(api.POST("/me/reauth", { body: { password: mine } }));
    return f();
  };
  const done = (d: { items: unknown[] }) => qc.setQueryData(["root-keys"], d);
  const add = useMutation({ mutationFn: () => confirmed(() => unwrap(api.POST("/server/root/keys", { body: { key } }))), onSuccess: (d) => { done(d); setKey(""); } });
  const remove = useMutation({ mutationFn: (fingerprint: string) => confirmed(() => unwrap(api.POST("/server/root/keys/remove", { body: { fingerprint } }))), onSuccess: done });
  const setPassword = useMutation({ mutationFn: () => confirmed(() => unwrap(api.PUT("/server/root/password", { body: { password: pw.a } }))), onSuccess: () => setPw({ a: "", b: "" }) });
  return (
    <Card className="space-y-4">
      <CardTitle id="root" className="scroll-mt-24">{t("rootAccess.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("rootAccess.help")}</p>
      <Field id="root-mine" label={t("rootAccess.yourPassword")}>
        <Input id="root-mine" type="password" autoComplete="current-password" className="max-w-xs" value={mine} onChange={(e) => setMine(e.target.value)} />
      </Field>
      <ErrorAlert error={keys.error ?? add.error ?? remove.error} />
      <div>
        <h3 className="mb-1 text-sm font-medium">{t("rootAccess.keys")}</h3>
        <ul className="divide-y divide-slate-100 rounded-xl border border-slate-100 text-sm dark:divide-slate-800 dark:border-slate-800">
          {keys.data?.items.map((k) => (
            <li key={k.fingerprint} className="flex items-center justify-between gap-2 px-3 py-2">
              <span className="min-w-0"><span className="font-mono text-xs">{k.type} {k.fingerprint}</span> <span className="text-slate-500">{k.comment}</span>{k.options && <span className="ml-1 text-xs text-amber-700 dark:text-amber-400">({t("rootAccess.options")})</span>}</span>
              <Button variant="ghost" disabled={!mine || remove.isPending} onClick={() => { if (window.confirm(t("rootAccess.removeConfirm"))) remove.mutate(k.fingerprint); }}>{t("rootAccess.remove")}</Button>
            </li>
          ))}
          {keys.data?.items.length === 0 && <li className="px-3 py-2 text-slate-500">{t("rootAccess.noKeys")}</li>}
        </ul>
        <form onSubmit={(e) => { e.preventDefault(); add.mutate(); }} className="mt-2 flex flex-wrap items-end gap-2">
          <Input aria-label={t("rootAccess.newKey")} placeholder="ssh-ed25519 AAAA... you@laptop" className="flex-1 font-mono text-xs" value={key} onChange={(e) => setKey(e.target.value)} />
          <Button type="submit" variant="secondary" disabled={!mine || !key || add.isPending}>{t("rootAccess.addKey")}</Button>
        </form>
      </div>
      <form onSubmit={(e) => { e.preventDefault(); setPassword.mutate(); }} className="space-y-2">
        <h3 className="text-sm font-medium">{t("rootAccess.password")}</h3>
        <div className="flex flex-wrap items-end gap-2">
          <Input type="password" autoComplete="new-password" aria-label={t("rootAccess.newPassword")} placeholder={t("rootAccess.newPassword")} className="max-w-xs" minLength={12} value={pw.a} onChange={(e) => setPw({ ...pw, a: e.target.value })} />
          <Input type="password" autoComplete="new-password" aria-label={t("rootAccess.repeat")} placeholder={t("rootAccess.repeat")} className="max-w-xs" value={pw.b} onChange={(e) => setPw({ ...pw, b: e.target.value })} />
          <Button type="submit" variant="secondary" disabled={!mine || pw.a.length < 12 || pw.a !== pw.b || setPassword.isPending}>{t("rootAccess.setPassword")}</Button>
        </div>
        {pw.b && pw.a !== pw.b && <p className="text-xs text-red-600">{t("rootAccess.mismatch")}</p>}
        <ErrorAlert error={setPassword.error} />
        {setPassword.isSuccess && <Alert kind="success">{t("rootAccess.passwordSet")}</Alert>}
      </form>
    </Card>
  );
}

/** The clock's network time and the server's own DNS resolvers (ADM-SRV-03, ADM-SRV-04). */
function HostNetCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const time = useQuery({ queryKey: ["server-time"], queryFn: () => unwrap(api.GET("/server/time")), refetchInterval: 30_000 });
  const res = useQuery({ queryKey: ["server-resolvers"], queryFn: () => unwrap(api.GET("/server/resolvers")) });
  const [ntp, setNtp] = useState<string>();
  const [dns, setDns] = useState<string>();
  const saveTime = useMutation({
    mutationFn: (enabled: boolean) => unwrap(api.PUT("/server/time", { body: { enabled, servers: list(ntp ?? time.data!.servers.join(" ")) } })),
    onSuccess: (d) => { qc.setQueryData(["server-time"], d); setNtp(undefined); },
  });
  const saveDns = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/resolvers", { body: { servers: list(dns ?? "") } })),
    onSuccess: (d) => { qc.setQueryData(["server-resolvers"], d); setDns(undefined); },
  });
  const tm = time.data;
  const r = res.data;
  return (
    <Card className="space-y-4">
      <CardTitle id="hostnet" className="scroll-mt-24">{t("hostnet.title")}</CardTitle>
      <ErrorAlert error={time.error ?? res.error} />
      {tm && (
        <div className="space-y-2 text-sm">
          <p>
            <span className="font-medium">{fmtDateTime(tm.now)}</span> ({tm.timezone}) ·{" "}
            {!tm.available ? t("hostnet.noNtp") : !tm.enabled ? <span className="text-amber-700 dark:text-amber-400">{t("hostnet.ntpOff")}</span>
              : tm.synchronized ? <span className="text-emerald-700 dark:text-emerald-400">{t("hostnet.synced", { server: tm.server || tm.address })}</span>
              : <span className="text-amber-700 dark:text-amber-400">{t("hostnet.notSynced")}</span>}
            {tm.enabled && tm.poll && <span className="text-slate-500"> · {t("hostnet.poll", { poll: tm.poll })}</span>}
          </p>
          <form onSubmit={(e) => { e.preventDefault(); saveTime.mutate(tm.enabled); }} className="flex flex-wrap items-end gap-2">
            <Field id="ntp" label={t("hostnet.ntpServers")}>
              <Input id="ntp" className="w-80" placeholder={t("hostnet.systemDefault")} value={ntp ?? tm.servers.join(" ")} onChange={(e) => setNtp(e.target.value)} />
            </Field>
            <Button type="submit" variant="secondary" disabled={saveTime.isPending || ntp === undefined}>{t("common.save")}</Button>
            <Button type="button" variant="ghost" disabled={saveTime.isPending || !tm.available} onClick={() => saveTime.mutate(!tm.enabled)}>{tm.enabled ? t("hostnet.turnOff") : t("hostnet.turnOn")}</Button>
          </form>
          <ErrorAlert error={saveTime.error} />
        </div>
      )}
      {r && (
        <div className="space-y-2 text-sm">
          <p>{t("hostnet.inUse")} <span className="font-mono">{r.in_use.join(", ") || "-"}</span></p>
          <form onSubmit={(e) => { e.preventDefault(); saveDns.mutate(); }} className="flex flex-wrap items-end gap-2">
            <Field id="dns" label={t("hostnet.resolvers")}>
              <Input id="dns" className="w-80" placeholder={t("hostnet.systemDefault")} value={dns ?? r.configured.join(" ")} onChange={(e) => setDns(e.target.value)} />
            </Field>
            <Button type="submit" variant="secondary" disabled={saveDns.isPending || dns === undefined}>{t("common.save")}</Button>
          </form>
          <p className="text-xs text-slate-500">{t("hostnet.resolversHelp")}</p>
          <ErrorAlert error={saveDns.error} />
        </div>
      )}
    </Card>
  );
}

/** Server-wide php.ini settings per PHP version (ADM-WEB-05). */
function PHPIniCard() {
  const { t } = useTranslation();
  const versions = useQuery({ queryKey: ["php-versions"], queryFn: () => unwrap(api.GET("/server/php-versions")), staleTime: 300_000 });
  const [version, setVersion] = useState("");
  const v = version || versions.data?.items[versions.data.items.length - 1] || "";
  return (
    <Card>
      <CardTitle id="php" className="scroll-mt-24">{t("phpIni.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("phpIni.help")}</p>
      <ErrorAlert error={versions.error} />
      {versions.data && versions.data.items.length === 0 && <p className="text-sm">{t("phpIni.none")}</p>}
      {v && (
        <>
          <label className="mb-3 block text-sm">{t("phpIni.version")}{" "}
            <select className={selectClass} value={v} onChange={(e) => setVersion(e.target.value)}>
              {versions.data?.items.map((x) => <option key={x} value={x}>PHP {x}</option>)}
            </select>
          </label>
          <PHPIniForm key={v} version={v} />
        </>
      )}
    </Card>
  );
}

function PHPIniForm({ version }: { version: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const path = { params: { path: { version } } };
  const q = useQuery({ queryKey: ["php-ini", version], queryFn: () => unwrap(api.GET("/server/php/{version}/ini", path)) });
  const [edits, setEdits] = useState<Record<string, string>>({});
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/php/{version}/ini", { ...path, body: { values: { ...q.data!.values, ...edits } } })),
    onSuccess: (d) => { qc.setQueryData(["php-ini", version], d); setEdits({}); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const value = (k: string) => edits[k] ?? q.data.values[k] ?? "";
  return (
    <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-3">
      <div className="grid gap-x-4 gap-y-2 md:grid-cols-2">
        {q.data.keys.map((k) => (
          <label key={k} className="flex items-center gap-2 text-sm">
            <span className="w-56 shrink-0 truncate font-mono text-xs" title={k}>{k}</span>
            <Input aria-label={k} placeholder={t("phpIni.default")} value={value(k)} onChange={(e) => setEdits({ ...edits, [k]: e.target.value })}
              className={k === "disable_functions" ? "font-mono text-xs" : ""} />
          </label>
        ))}
      </div>
      <ErrorAlert error={save.error} />
      {save.isSuccess && <Alert kind="success">{t("phpIni.saved", { version })}</Alert>}
      <Button type="submit" disabled={save.isPending || Object.keys(edits).length === 0}>{t("common.save")}</Button>
    </form>
  );
}

function UpdatesCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["server-updates"], queryFn: () => unwrap(api.GET("/server/updates")), enabled: false, retry: false });
  const u = q.data;
  return (
    <Card>
      <CardTitle id="updates" className="scroll-mt-24">{t("settings.updates")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("settings.updatesHint")}</p>
      <Button variant="secondary" disabled={q.isFetching} onClick={() => void q.refetch()}>{t("settings.checkUpdates")}</Button>
      <div className="mt-3 space-y-2 text-sm">
        <ErrorAlert error={q.error} />
        {u && (
          <>
            <p>{t("settings.currentVersion", { v: u.current })}{u.development && ` (${t("settings.devBuild")})`}</p>
            {u.error ? <Alert kind="info">{u.error}</Alert>
              : u.available ? <Alert kind="info">{t("settings.newVersion", { v: u.latest })} <a className="underline" href={u.url} target="_blank" rel="noreferrer">{t("settings.releaseNotes")}</a></Alert>
                : <p className="text-green-700 dark:text-green-400">{u.development ? t("settings.latestIs", { v: u.latest }) : t("settings.upToDate")}</p>}
          </>
        )}
      </div>
    </Card>
  );
}

function PowerCard() {
  const { t } = useTranslation();
  const [mode, setMode] = useState<"graceful" | "forced">("graceful");
  const [password, setPassword] = useState("");
  const rebuild = useMutation({ mutationFn: () => unwrap(api.POST("/server/rebuild")) });
  const reboot = useMutation({
    mutationFn: () => unwrap(api.POST("/server/reboot", { body: { mode, password } })),
    onSuccess: () => setPassword(""),
  });
  return (
    <Card>
      <CardTitle>{t("settings.power")}</CardTitle>
      <div className="space-y-6">
        <div>
          <p className="mb-2 text-sm text-slate-500">{t("settings.rebuildHint")}</p>
          <Button variant="secondary" disabled={rebuild.isPending}
            onClick={() => window.confirm(t("settings.confirmRebuild")) && rebuild.mutate()}>{t("settings.rebuild")}</Button>
          <ErrorAlert error={rebuild.error} />
          {rebuild.data && <Alert kind="success">{t("settings.rebuilding", { accounts: rebuild.data.queued.accounts ?? 0, zones: rebuild.data.queued.zones ?? 0 })}</Alert>}
        </div>
        <form onSubmit={(e) => { e.preventDefault(); window.confirm(t("settings.confirmReboot")) && reboot.mutate(); }} className="space-y-3">
          <p className="text-sm text-slate-500">{t("settings.rebootHint")}</p>
          <div className="flex flex-wrap items-end gap-3">
            <Field id="rb-mode" label={t("settings.rebootMode")}>
              <select id="rb-mode" className={selectClass} value={mode} onChange={(e) => setMode(e.target.value as "graceful" | "forced")}>
                <option value="graceful">{t("settings.graceful")}</option>
                <option value="forced">{t("settings.forced")}</option>
              </select>
            </Field>
            <Field id="rb-pw" label={t("settings.yourPassword")}>
              <Input id="rb-pw" type="password" required autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
            </Field>
            <Button type="submit" variant="secondary" disabled={reboot.isPending}>{t("settings.reboot")}</Button>
          </div>
          <ErrorAlert error={reboot.error} />
          {reboot.isSuccess && <Alert kind="info">{t("settings.rebooting")}</Alert>}
        </form>
      </div>
    </Card>
  );
}

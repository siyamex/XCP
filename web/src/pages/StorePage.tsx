import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { BrandFooter, BrandMark } from "../branding";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { generatePassword } from "../lib/password";
import { fmtDate } from "../lib/format";
import { money } from "./BillingPage";

type Plan = components["schemas"]["StorePlan"];

/** The public store (ADR-0127): a visitor picks a package, gives a name and domain, pays at Stripe, and gets an account. No login. */
export function StorePage() {
  const { t } = useTranslation();
  const words = useQuery({ queryKey: ["store-plans"], queryFn: () => unwrap(api.GET("/store/plans")), retry: false });
  const page = words.data?.page;
  const params = new URLSearchParams(window.location.search);
  const orderId = params.get("order");
  return (
    <div className="mx-auto max-w-5xl space-y-6 p-4 sm:p-8">
      <div className="flex items-center justify-between"><BrandMark /><Link to="/login" className="text-sm text-blue-700 hover:underline dark:text-blue-400">{t("store.signIn")}</Link></div>
      <h1 className="text-3xl font-bold">{page?.title || t("store.title")}</h1>
      {page?.intro && <p className="text-slate-600 dark:text-slate-400">{page.intro}</p>}
      {orderId ? <Status id={orderId} canceled={params.get("canceled") === "1"} /> : <Shop terms={page?.terms_url} />}
      <BrandFooter />
    </div>
  );
}

/** After Stripe: only the webhook says paid, so the page waits for the order to become an account. */
function Status({ id, canceled }: { id: string; canceled: boolean }) {
  const { t } = useTranslation();
  const q = useQuery({
    queryKey: ["store-order", id], retry: false,
    queryFn: () => unwrap(api.GET("/store/orders/{id}", { params: { path: { id } } })),
    refetchInterval: (x) => (x.state.data?.status === "active" ? false : 3000),
  });
  if (q.isPending) return <Spinner />;
  const st = q.data?.status;
  return (
    <Card className="space-y-3">
      {st === "active" ? <>
        <CardTitle>{t("store.ready")}</CardTitle><p>{t("store.readyHelp")}</p>
        <Receipt id={id} />
        <Link to="/login"><Button>{t("store.signIn")}</Button></Link>
      </> : st === "paid" ? <><CardTitle>{t("store.setting")}</CardTitle><p>{t("store.settingHelp")}</p><Receipt id={id} /></>
        : canceled ? <><CardTitle>{t("store.canceled")}</CardTitle><Link to="/store"><Button variant="secondary">{t("store.back")}</Button></Link></>
        : st === "awaiting_payment" ? <><CardTitle>{t("store.waiting")}</CardTitle><p>{t("store.waitingHelp")}</p></>
        : <ErrorAlert error={q.error} />}
    </Card>
  );
}

function Shop({ terms }: { terms?: string }) {
  const { t } = useTranslation();
  const plans = useQuery({ queryKey: ["store-plans"], queryFn: () => unwrap(api.GET("/store/plans")), retry: false });
  const [chosen, setChosen] = useState<Plan>();
  if (plans.isPending) return <Spinner />;
  if (!plans.data) return <ErrorAlert error={plans.error} />;
  return (
    <>
      {plans.data.items.length === 0 && <Alert kind="info">{t("store.none")}</Alert>}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {plans.data.items.map((p) => (
          <Card key={p.package_id} className="space-y-2">
            <CardTitle>{p.name}</CardTitle>
            <p className="text-2xl font-semibold">{p.price_minor ? money(p.price_minor, p.currency) : t("store.free")}{p.cycle !== "once" && <span className="text-sm font-normal text-slate-500"> {t(`store.per.${p.cycle}`)}</span>}</p>
            <p className="text-sm text-slate-500">{p.blurb}</p>
            <ul className="space-y-0.5 text-sm">
              {LIMIT_ORDER.filter((k) => k in p.limits).map((k) => [k, p.limits[k]] as const).map(([k, v]) => <li key={k}>{t(`store.limit.${k}`, { value: v == null ? t("store.unlimited") : k.endsWith("_mb") ? fmtMB(v) : v })}</li>)}
            </ul>
            <Button onClick={() => setChosen(p)}>{t("store.order")}</Button>
          </Card>
        ))}
      </div>
      {chosen && <OrderForm plan={chosen} terms={terms} />}
      <DomainCard />
      <RenewCard />
    </>
  );
}

function OrderForm({ plan, terms }: { plan: Plan; terms?: string }) {
  const { t } = useTranslation();
  const [f, setF] = useState({ email: "", username: "", domain: "", password: generatePassword() });
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const order = useMutation({
    mutationFn: () => unwrap(api.POST("/store/orders", { body: { package_id: plan.package_id, ...f } })),
    onSuccess: (r) => { window.location.href = r.checkout_url ?? `/store?order=${r.id}`; },
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("store.orderName", { name: plan.name })}</CardTitle>
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); order.mutate(); }}>
        <Field id="o-email" label={t("store.email")}><Input id="o-email" type="email" required autoComplete="email" value={f.email} onChange={set("email")} /></Field>
        <Field id="o-domain" label={t("store.domain")}><Input id="o-domain" required placeholder="example.com" value={f.domain} onChange={set("domain")} /></Field>
        <Field id="o-user" label={t("store.username")}><Input id="o-user" required autoComplete="username" value={f.username} onChange={set("username")} /></Field>
        <Field id="o-pass" label={t("store.password")}><Input id="o-pass" required autoComplete="new-password" value={f.password} onChange={set("password")} /></Field>
        <p className="text-xs text-slate-500 sm:col-span-2">{t("store.passwordHelp")}</p>
        {terms && <p className="text-xs text-slate-500 sm:col-span-2">{t("store.acceptTerms")} <a className="underline" href={terms} target="_blank" rel="noreferrer">{t("store.terms")}</a></p>}
        <div className="sm:col-span-2"><ErrorAlert error={order.error} /></div>
        <div><Button type="submit" disabled={order.isPending}>{plan.price_minor ? t("store.pay", { price: money(plan.price_minor, plan.currency) }) : t("store.create")}</Button></div>
      </form>
    </Card>
  );
}

/** Renewing needs no login (a suspended customer cannot sign in): the username and the email of the order. */
function RenewCard() {
  const { t } = useTranslation();
  const [f, setF] = useState({ username: "", email: "" });
  const renew = useMutation({
    mutationFn: () => unwrap(api.POST("/store/renew", { body: f })),
    onSuccess: (r) => { window.location.href = r.checkout_url ?? `/store?order=${r.id}`; },
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("store.renewTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("store.renewHelp")}</p>
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); renew.mutate(); }}>
        <Field id="r-user" label={t("store.username")}><Input id="r-user" required autoComplete="username" value={f.username} onChange={(e) => setF({ ...f, username: e.target.value })} /></Field>
        <Field id="r-email" label={t("store.email")}><Input id="r-email" type="email" required autoComplete="email" value={f.email} onChange={(e) => setF({ ...f, email: e.target.value })} /></Field>
        <div className="sm:col-span-2"><ErrorAlert error={renew.error} /></div>
        <div><Button type="submit" variant="secondary" disabled={renew.isPending}>{t("store.renew")}</Button></div>
      </form>
    </Card>
  );
}

/** The receipt of a paid order, printable. */
function Receipt({ id }: { id: string }) {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["store-receipt", id], retry: false, queryFn: () => unwrap(api.GET("/store/orders/{id}/receipt", { params: { path: { id } } })) });
  if (!q.data) return null;
  const r = q.data;
  return (
    <div className="space-y-1 rounded-md border border-slate-200 p-3 text-sm dark:border-slate-700">
      <div className="font-semibold">{t("store.receipt", { n: r.number })}</div>
      <div>{fmtDate(r.date)} · {r.email}</div>
      <div>{r.package}{r.domain ? ` · ${r.domain}` : ""}{r.kind === "renewal" ? ` (${t("billing.renewal")})` : ""}</div>
      {r.seller.name && <div className="text-slate-500">{r.seller.name}{r.seller.address ? `, ` : ""}{r.seller.tax_id ? ` · ` : ""}</div>}
      <div className="font-medium">{money(r.amount_minor, r.currency)}</div>
      {r.tax_minor > 0 && <div className="text-slate-500">{t("store.taxIncluded", { tax: money(r.tax_minor, r.currency), name: r.seller.tax_name, rate: r.seller.tax_bp / 100, net: money(r.net_minor, r.currency) })}</div>}
      <Button type="button" variant="ghost" onClick={() => window.print()}>{t("store.print")}</Button>
    </div>
  );
}

const fmtMB = (mb: number) => (mb >= 1024 ? `${+(mb / 1024).toFixed(1)} GB` : `${mb} MB`);

const LIMIT_ORDER = ["disk_mb", "bandwidth_mb", "mailboxes", "databases", "addon_domains", "ftp_accounts"];

/** Domain search: asks the public registries, and sells the endings the admin priced (ADR-0141). */
function DomainCard() {
  const { t } = useTranslation();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [years, setYears] = useState(1);
  const search = useMutation({ mutationFn: () => unwrap(api.GET("/store/domains/search", { params: { query: { name } } })) });
  const buy = useMutation({
    mutationFn: () => unwrap(api.POST("/store/domain-orders", { body: { domain: search.data?.domain ?? name, email, years } })),
    onSuccess: (r) => { window.location.href = r.checkout_url ?? `/store?order=${r.id}`; },
  });
  const r = search.data;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("store.domainTitle")}</CardTitle>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); search.mutate(); }}>
        <div className="w-full max-w-sm"><Field id="d-name" label={t("store.domain")}><Input id="d-name" required placeholder="example.com" value={name} onChange={(e) => setName(e.target.value)} /></Field></div>
        <Button type="submit" variant="secondary" disabled={search.isPending}>{t("store.search")}</Button>
      </form>
      <ErrorAlert error={search.error} />
      {r && (
        <div className="space-y-2">
          {r.available === null ? <Alert kind="info">{t("store.domainUnknown", { domain: r.domain })}</Alert>
            : r.available ? (r.orderable ? <Alert kind="info">{t("store.domainFree", { domain: r.domain, price: money(r.price_minor, r.currency) })}</Alert> : <Alert kind="info">{t("store.domainFreeNotSold", { tld: r.tld })}</Alert>)
              : <Alert kind="error">{t("store.domainTaken", { domain: r.domain })}</Alert>}
          {r.orderable && (
            <form className="grid gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); buy.mutate(); }}>
              <Field id="d-email" label={t("store.email")}><Input id="d-email" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
              <Field id="d-years" label={t("store.years")}>
                <select id="d-years" className="w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={years} onChange={(e) => setYears(Number(e.target.value))}>
                  {[1, 2, 3, 5, 10].map((y) => <option key={y} value={y}>{y}</option>)}
                </select>
              </Field>
              <div className="flex items-end"><Button type="submit" disabled={buy.isPending}>{t("store.pay", { price: money(r.price_minor * years, r.currency) })}</Button></div>
              <div className="sm:col-span-3"><ErrorAlert error={buy.error} /></div>
            </form>
          )}
        </div>
      )}
    </Card>
  );
}

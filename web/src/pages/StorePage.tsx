import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { BrandFooter, BrandMark } from "../branding";
import { ErrorAlert } from "../components/ErrorAlert";
import { FreeName } from "../components/FreeName";
import { PublicHelp } from "../components/Knowledgebase";
import { PointingText, type Pointing } from "../components/PointDomain";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { generatePassword } from "../lib/password";
import { useMe } from "../auth";
import { money } from "./BillingPage";
import { InvoiceView } from "./InvoiceView";

type Plan = components["schemas"]["StorePlan"];
type Profile = components["schemas"]["BillingProfile"];
type Addon = components["schemas"]["StoreAddon"];
type Currencies = components["schemas"]["StoreCurrencies"];
type StoreBundle = components["schemas"]["StoreBundle"];

/** The public store (ADR-0127): a visitor picks a package, gives a name and domain, pays at Stripe, and gets an account. No login. */
const refKey = "xcp-store-ref";

/** The affiliate code from a link (ADR-0178), kept for 60 days so a visitor who comes back later still counts. */
function storeRef(): string | undefined {
  const fromLink = new URLSearchParams(window.location.search).get("ref");
  try {
    if (fromLink) localStorage.setItem(refKey, JSON.stringify({ code: fromLink, at: Date.now() }));
    const saved = JSON.parse(localStorage.getItem(refKey) ?? "null") as { code: string; at: number } | null;
    return saved && Date.now() - saved.at < 60 * 864e5 ? saved.code : undefined;
  } catch {
    return fromLink ?? undefined;
  }
}

/** The reseller whose store this is (?seller=, ADR-0182); none for the admins' store. */
function storeSeller(): string | undefined {
  return new URLSearchParams(window.location.search).get("seller") || undefined;
}

const sellerQuery = () => ({ params: { query: { seller: storeSeller() } } });

/** A package sold only by its link (?package=, ADR-0215). */
const linkedPackage = () => new URLSearchParams(window.location.search).get("package") || undefined;

const plansQuery = () => ({ params: { query: { seller: storeSeller(), package: linkedPackage() } } });

export function StorePage() {
  const { t } = useTranslation();
  const words = useQuery({ queryKey: ["store-plans", storeSeller(), linkedPackage()], queryFn: () => unwrap(api.GET("/store/plans", plansQuery())), retry: false });
  const page = words.data?.page;
  const params = new URLSearchParams(window.location.search);
  useState(storeRef); // saves a ?ref= from the link once, on the first render
  const orderId = params.get("order") ?? params.get("invoice");
  const returned = params.get("paypal") === "1" ? "paypal" : params.get("check") === "1" ? "check" : params.get("canceled") === "1" ? "canceled" : params.get("paid") === "1" ? "paid" : "";
  const me = useMe().data; // signed in, an order joins the customer's accounts (ADR-0207); this also sets the CSRF token it is sent with
  return (
    <div className="mx-auto max-w-5xl space-y-6 p-4 sm:p-8">
      <div className="flex items-center justify-between"><BrandMark /><Link to="/login" className="text-sm text-blue-700 hover:underline dark:text-blue-400">{t("store.signIn")}</Link></div>
      <h1 className="text-3xl font-bold">{page?.title || t("store.title")}</h1>
      {page?.intro && <p className="text-slate-600 dark:text-slate-400">{page.intro}</p>}
      {!orderId && me?.role === "user" && !me.sub_user && <Alert kind="info">{t("store.signedInAs", { user: me.username })}</Alert>}
      {orderId ? <Status id={orderId} returned={returned} /> : <Shop terms={page?.terms_url} />}
      {!orderId && !storeSeller() && <PublicHelp />}
      <BrandFooter />
    </div>
  );
}

/** An order or invoice: a new account says when it is ready; everything else is the invoice, to pay or to keep. */
function Status({ id, returned }: { id: string; returned: "paid" | "paypal" | "check" | "canceled" | "" }) {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["store-invoice", id], retry: false, queryFn: () => unwrap(api.GET("/store/orders/{id}/invoice", { params: { path: { id } } })) });
  const ready = q.data?.kind === "new" && q.data.status === "active";
  return (
    <div className="space-y-4">
      {ready && (
        <Card className="space-y-3">
          <CardTitle>{t("store.ready")}</CardTitle><p>{t("store.readyHelp")}</p>
          <Link to="/login"><Button>{t("store.signIn")}</Button></Link>
        </Card>
      )}
      <InvoiceView id={id} returned={returned} />
      <a href={storeSeller() ? `/store?seller=${encodeURIComponent(storeSeller()!)}` : "/store"} className="text-sm text-blue-700 hover:underline print:hidden dark:text-blue-400">{t("store.back")}</a>
    </div>
  );
}

function Shop({ terms }: { terms?: string }) {
  const { t } = useTranslation();
  const plans = useQuery({ queryKey: ["store-plans", storeSeller(), linkedPackage()], queryFn: () => unwrap(api.GET("/store/plans", plansQuery())), retry: false });
  const [picked, setPicked] = useState<{ plan: Plan; bundle?: StoreBundle }>();
  const setChosen = (plan: Plan, bundle?: StoreBundle) => {
    setPicked({ plan, bundle });
    setTimeout(() => document.getElementById("order-form")?.scrollIntoView({ behavior: "smooth" }));
  };
  const [domain, setDomain] = useState(""); // a free name chosen before the package (ADR-0261)
  if (plans.isPending) return <Spinner />;
  if (!plans.data) return <ErrorAlert error={plans.error} />;
  const chosen = picked?.plan ?? plans.data.items.find((p) => p.package_id === linkedPackage());
  const bundles = (plans.data.bundles ?? []).map((b) => ({ b, plan: plans.data.items.find((p) => p.package_id === b.package_id) })).filter((x) => x.plan);
  const groups = [...new Set(plans.data.items.map((p) => p.category))];
  return (
    <>
      {plans.data.items.length === 0 && <Alert kind="info">{t("store.none")}</Alert>}
      {plans.data.offered.length > 0 && (domain ? (
        <Alert kind="info"><span className="flex flex-wrap items-center justify-between gap-2"><span>{t(chosen ? "offered.chosen" : "offered.pickPackage", { name: domain })}</span><Button variant="secondary" onClick={() => setDomain("")}>{t("offered.another")}</Button></span></Alert>
      ) : (
        <Card className="space-y-3">
          <CardTitle>{t("offered.storeTitle")}</CardTitle>
          <p className="text-sm text-slate-500">{t("offered.storeHelp", { names: plans.data.offered.map((n) => "." + n).join(", ") })}</p>
          <FreeName start={wished(plans.data.offered)} action={t("offered.choose")} onChoose={setDomain} />
        </Card>
      ))}
      {bundles.length > 0 && <section className="space-y-3">
        <h2 className="text-xl font-semibold">{t("bundles.storeTitle")}</h2>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {bundles.map(({ b, plan }) => (
            <Card key={b.id} className="space-y-2 border-emerald-300 dark:border-emerald-800">
              <CardTitle>{b.name}</CardTitle>
              <p className="text-2xl font-semibold">{money(b.price_minor - b.discount_minor, b.currency)} <span className="text-sm font-normal text-slate-500">{t("bundles.first", { per: t(`store.per.${b.cycle}`) })}</span></p>
              {b.discount_minor > 0 && <p className="text-sm text-emerald-700 dark:text-emerald-300">{t("bundles.save", { amount: money(b.discount_minor, b.currency), was: money(b.price_minor, b.currency) })}</p>}
              <p className="text-sm text-slate-500">{b.blurb}</p>
              <ul className="list-inside list-disc text-sm">{[b.package, ...b.addons].map((n) => <li key={n}>{n}</li>)}</ul>
              <Button onClick={() => setChosen(plan!, b)}>{t("store.order")}</Button>
            </Card>
          ))}
        </div>
      </section>}
      {groups.map((g) => <section key={g} className="space-y-3">
      {groups.length > 1 && <h2 className="text-xl font-semibold">{g || t("catalogue.otherPlans")}</h2>}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {plans.data.items.filter((p) => p.category === g).map((p) => (
          <Card key={p.package_id} className="space-y-2">
            <CardTitle>{p.name}</CardTitle>
            <p className="text-2xl font-semibold">{p.price_minor ? money(p.price_minor, p.currency) : t("store.free")}{p.cycle !== "once" && <span className="text-sm font-normal text-slate-500"> {t(`store.per.${p.cycle}`)}</span>}</p>
            {(p.cycles ?? []).filter((c) => c.cycle !== p.cycle).map((c) => <p key={c.cycle} className="text-sm text-slate-500">{t("store.orCycle", { price: money(c.price_minor, p.currency), per: t(`store.per.${c.cycle}`) })}</p>)}
            {p.setup_minor > 0 && <p className="text-sm text-slate-500">{t("catalogue.setupFee", { price: money(p.setup_minor, p.currency) })}</p>}
            {p.over_minor > 0 && p.limits.bandwidth_mb != null && <p className="text-sm text-slate-500">{t("items.overNote", { price: money(p.over_minor, p.currency) })}</p>}
            {p.trial_days > 0 && <p className="text-sm font-medium text-emerald-700 dark:text-emerald-300">{t("catalogue.freeTrial", { n: p.trial_days })}</p>}
            <p className="text-sm text-slate-500">{p.blurb}</p>
            <ul className="space-y-0.5 text-sm">
              {LIMIT_ORDER.filter((k) => k in p.limits).map((k) => [k, p.limits[k]] as const).map(([k, v]) => <li key={k}>{t(`store.limit.${k}`, { value: v == null ? t("store.unlimited") : k.endsWith("_mb") ? fmtMB(v) : v })}</li>)}
            </ul>
            <Button onClick={() => setChosen(p)}>{t("store.order")}</Button>
          </Card>
        ))}
      </div>
      </section>)}
      {chosen && <OrderForm key={(picked?.bundle?.id ?? chosen.package_id) + domain} freeName={domain} plan={chosen} bundle={picked?.bundle} terms={terms} pointing={plans.data.pointing} addons={plans.data.addons} currencies={plans.data.currencies} />}
      {!storeSeller() && <DomainCard />}
      <RenewCard />
    </>
  );
}

/** The name from a search on the home page (?domain=), unless it is a domain to register. */
function wished(offered: string[]) {
  const q = (new URLSearchParams(window.location.search).get("domain") ?? "").trim().toLowerCase();
  const base = offered.find((n) => q.endsWith("." + n));
  return base ? q.slice(0, -base.length - 1) : q.includes(".") ? "" : q;
}

function OrderForm({ freeName, plan, bundle, terms, pointing, addons, currencies }: { freeName: string; plan: Plan; bundle?: StoreBundle; terms?: string; pointing: Pointing; addons: Addon[]; currencies?: Currencies | null }) {
  const { t } = useTranslation();
  const [f, setF] = useState({ email: "", username: "", domain: freeName, password: generatePassword() });
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const cycles = plan.cycles?.length ? plan.cycles : [{ cycle: plan.cycle, price_minor: plan.price_minor }];
  const linked = new URLSearchParams(window.location.search).get("cycle"); // from a price on the home page (ADR-0247)
  const [cycle, setCycle] = useState((bundle?.cycle ?? cycles.find((c) => c.cycle === linked)?.cycle ?? plan.cycle) as Plan["cycle"]); // a bundle fixes the cycle, add-ons and coupon (ADR-0238)
  const [code, setCode] = useState("");
  const [coupon, setCoupon] = useState(""); // the code last applied
  const [profile, setProfile] = useState<Profile>({});
  const buyer = Object.values(profile).some(Boolean) ? profile : undefined;
  const [extras, setExtras] = useState<string[]>([]);
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [agreed, setAgreed] = useState(false);
  // ADR-0228: other currencies, converted at the store's rate; the server converts the same way when the order is placed.
  const rateOf = (c: string) => (c === currencies?.base ? 1e6 : currencies?.rates.find((r) => r.code === c)?.rate_micro);
  const choices = !bundle && currencies && rateOf(plan.currency) ? [currencies.base, ...currencies.rates.map((r) => r.code)] : [];
  const [cur, setCur] = useState(plan.currency);
  const conv = (amount: number) => (cur === plan.currency ? amount : Math.round((amount * rateOf(cur)!) / rateOf(plan.currency)!));
  const offered = plan.trial_days > 0 || bundle ? [] : addons.filter((a) => a.id && a.currency === cur);
  // ADR-0229: the order's domain registered or transferred here too, checked when the field is left.
  const [domAction, setDomAction] = useState<"" | "register" | "transfer">("");
  const [domYears, setDomYears] = useState(1);
  const [authCode, setAuthCode] = useState("");
  const [checked, setChecked] = useState("");
  const look = useQuery({ queryKey: ["store-domain", checked], enabled: !!domAction && checked.includes("."), retry: false, queryFn: () => unwrap(api.GET("/store/domains/search", { params: { query: { name: checked } } })) });
  const dom = domAction && plan.trial_days === 0 ? { domain: f.domain, domain_action: domAction, domain_years: domAction === "register" ? domYears : 1 } : {};
  // Without a coupon the quote is not rate limited; with one it is asked once per change, not per keystroke.
  const quote = useQuery({
    queryKey: ["store-quote", plan.package_id, bundle?.id, cycle, coupon, profile.country ?? "", profile.tax_id ?? "", extras, cur, domAction, checked, domYears], retry: false,
    queryFn: () => unwrap(api.POST("/store/quote", { ...sellerQuery(), body: { package_id: plan.package_id, bundle: bundle?.id, cycle, coupon: coupon || undefined, profile: buyer, addons: extras, currency: cur, ...(checked.includes(".") ? dom : {}) } })),
  });
  const order = useMutation({
    mutationFn: () => unwrap(api.POST("/store/orders", { ...sellerQuery(), body: { package_id: plan.package_id, bundle: bundle?.id, ...f, cycle, coupon: coupon || undefined, profile: buyer, ref: storeSeller() ? undefined : storeRef(), addons: extras, answers, accept_terms: agreed, currency: cur, ...dom, auth_code: domAction === "transfer" ? authCode : undefined } })),
    onSuccess: (r) => { window.location.href = r.checkout_url ?? `/store?order=${r.id}${storeSeller() ? `&seller=${encodeURIComponent(storeSeller()!)}` : ""}`; },
  });
  const q = quote.data;
  const total = q?.total_minor ?? conv(cycles.find((c) => c.cycle === cycle)?.price_minor ?? plan.price_minor);
  const p = (k: keyof Profile) => (e: { target: { value: string } }) => setProfile({ ...profile, [k]: e.target.value });
  return (
    <Card id="order-form" className="scroll-mt-6 space-y-3">
      <CardTitle>{t("store.orderName", { name: bundle?.name ?? plan.name })}</CardTitle>
      {bundle && <p className="text-sm text-slate-500">{t("bundles.contains", { items: [bundle.package, ...bundle.addons].join(", "), per: t(`store.per.${bundle.cycle}`) })}</p>}
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); order.mutate(); }}>
        {cycles.length > 1 && !bundle && (
          <Field id="o-cycle" label={t("billing.cycle")}>
            <select id="o-cycle" className={selectClass} value={cycle} onChange={(e) => setCycle(e.target.value as Plan["cycle"])}>
              {cycles.map((c) => <option key={c.cycle} value={c.cycle}>{money(conv(c.price_minor), cur)} {t(`store.per.${c.cycle}`)}</option>)}
            </select>
          </Field>
        )}
        {choices.length > 1 && (
          <Field id="o-currency" label={t("currencies.choose")}>
            <select id="o-currency" className={selectClass} value={cur} onChange={(e) => { setCur(e.target.value); setExtras([]); }}>
              {choices.map((c) => <option key={c} value={c}>{c.toUpperCase()}</option>)}
            </select>
          </Field>
        )}
        {!storeSeller() && !bundle && <Field id="o-coupon" label={t("store.coupon")}>
          <div className="flex gap-2">
            <Input id="o-coupon" value={code} autoComplete="off" onChange={(e) => setCode(e.target.value)} />
            <Button type="button" variant="secondary" disabled={!code || code === coupon} onClick={() => setCoupon(code.trim())}>{t("store.apply")}</Button>
          </div>
        </Field>}
        <Field id="o-email" label={t("store.email")}><Input id="o-email" type="email" required autoComplete="email" value={f.email} onChange={set("email")} /></Field>
        <Field id="o-domain" label={t("store.domain")}><Input id="o-domain" required readOnly={!!freeName} placeholder="example.com" value={f.domain} onChange={set("domain")} onBlur={() => setChecked(f.domain.trim().toLowerCase())} /></Field>
        {plan.trial_days === 0 && !freeName && <fieldset className="space-y-1 sm:col-span-2">
          <legend className="text-sm font-medium">{t("bundle.title")}</legend>
          {(["", "register", "transfer"] as const).map((a) => <label key={a} className="mr-4 inline-flex items-center gap-1 text-sm"><input type="radio" name="o-domact" checked={domAction === a} onChange={() => { setDomAction(a); setChecked(f.domain.trim().toLowerCase()); }} />{t(`bundle.${a || "own"}`)}</label>)}
          {domAction && look.data && <p className="text-sm text-slate-600 dark:text-slate-400">{
            !look.data.price_minor ? t("bundle.notSold", { tld: look.data.tld }) :
            domAction === "register" ? (look.data.available ? t("bundle.free", { domain: look.data.domain, price: money(look.data.price_minor, look.data.currency) }) : t("bundle.taken", { domain: look.data.domain })) :
            (look.data.transferable ? t("bundle.transferable", { domain: look.data.domain, price: money(look.data.price_minor, look.data.currency) }) : t("bundle.notTransferable", { domain: look.data.domain }))
          }</p>}
          {domAction && look.isError && <ErrorAlert error={look.error} />}
          {domAction === "register" && <Field id="o-domyears" label={t("bundle.years")}><select id="o-domyears" className={selectClass} value={domYears} onChange={(e) => setDomYears(Number(e.target.value))}>{[1, 2, 3, 5, 10].map((y) => <option key={y} value={y}>{y}</option>)}</select></Field>}
          {domAction === "transfer" && <Field id="o-auth" label={t("bundle.authCode")}><Input id="o-auth" required autoComplete="off" maxLength={64} value={authCode} onChange={(e) => setAuthCode(e.target.value)} /></Field>}
        </fieldset>}
        <Field id="o-user" label={t("store.username")}><Input id="o-user" required autoComplete="username" value={f.username} onChange={set("username")} /></Field>
        <Field id="o-pass" label={t("store.password")}><Input id="o-pass" required autoComplete="new-password" value={f.password} onChange={set("password")} /></Field>
        <p className="text-xs text-slate-500 sm:col-span-2">{t("store.passwordHelp")}</p>
        {plan.fields.map((q) => <Field key={q.id} id={`o-q-${q.id}`} label={q.label + (q.required ? "" : ` ${t("catalogue.optional")}`)}><Input id={`o-q-${q.id}`} required={q.required} maxLength={500} value={answers[q.id] ?? ""} onChange={(e) => setAnswers({ ...answers, [q.id]: e.target.value })} /></Field>)}
        {offered.length > 0 && <fieldset className="space-y-1 sm:col-span-2">
          <legend className="text-sm font-medium">{t("catalogue.addons")}</legend>
          {offered.map((a) => <label key={a.id} className="flex items-center gap-2 text-sm"><input type="checkbox" checked={extras.includes(a.id!)} onChange={(e) => setExtras(e.target.checked ? [...extras, a.id!] : extras.filter((x) => x !== a.id))} />{a.name} · {money(a.price_minor, a.currency)} {t(`store.per.${a.cycle}`)}</label>)}
        </fieldset>}
        {!freeName && <div className="rounded-xl bg-slate-50 p-3 sm:col-span-2 dark:bg-slate-900">
          <p className="text-sm font-medium">{t("pointing.title")}</p>
          <p className="mb-1 text-xs text-slate-500">{t(pointing.nameservers.length || pointing.ipv4 || pointing.ipv6 ? "pointing.storeHelp" : "pointing.storeHelpNone")}</p>
          <PointingText {...pointing} />
        </div>}
        <details className="sm:col-span-2">
          <summary className="cursor-pointer text-sm font-medium">{t("store.details")}</summary>
          <p className="mt-1 text-xs text-slate-500">{t("store.detailsHelp")}</p>
          <div className="mt-2 grid gap-3 sm:grid-cols-2">
            <Field id="o-name" label={t("profile.name")}><Input id="o-name" autoComplete="name" value={profile.name ?? ""} onChange={p("name")} /></Field>
            <Field id="o-company" label={t("profile.company")}><Input id="o-company" autoComplete="organization" value={profile.company ?? ""} onChange={p("company")} /></Field>
            <Field id="o-address" label={t("profile.address")}><Input id="o-address" autoComplete="street-address" value={profile.address ?? ""} onChange={p("address")} /></Field>
            <Field id="o-city" label={t("profile.city")}><Input id="o-city" autoComplete="address-level2" value={profile.city ?? ""} onChange={p("city")} /></Field>
            <Field id="o-postcode" label={t("profile.postcode")}><Input id="o-postcode" autoComplete="postal-code" value={profile.postcode ?? ""} onChange={p("postcode")} /></Field>
            <Field id="o-country" label={t("profile.country")}><Input id="o-country" autoComplete="country" maxLength={2} placeholder="DE" value={profile.country ?? ""} onChange={(e) => setProfile({ ...profile, country: e.target.value.toUpperCase() })} /></Field>
            <Field id="o-taxid" label={t("billing.taxId")}><Input id="o-taxid" value={profile.tax_id ?? ""} onChange={p("tax_id")} /></Field>
          </div>
        </details>
        {q && (
          <div className="space-y-0.5 text-sm sm:col-span-2">
            {q.discount_minor > 0 && <div>{t("store.discount", { amount: money(q.discount_minor, cur) })}</div>}
            {q.tax_minor > 0 && <div className="text-slate-500">{t("store.taxIncluded", { tax: money(q.tax_minor, cur), name: q.tax_name, rate: q.tax_bp / 100, net: money(q.net_minor, cur) })}</div>}
            {q.reverse_charge && <div className="text-slate-500">{t("invoice.reverseCharge")}</div>}
          </div>
        )}
        {terms && <label className="flex items-center gap-2 text-sm sm:col-span-2"><input type="checkbox" required checked={agreed} onChange={(e) => setAgreed(e.target.checked)} />{t("catalogue.agree")} <a className="underline" href={terms} target="_blank" rel="noreferrer">{t("store.terms")}</a></label>}
        {plan.trial_days > 0 && <p className="text-sm text-emerald-700 sm:col-span-2 dark:text-emerald-300">{t("catalogue.trialOrder", { n: plan.trial_days })}</p>}
        <div className="sm:col-span-2"><ErrorAlert error={order.error ?? (coupon ? quote.error : null)} /></div>
        <div><Button type="submit" disabled={order.isPending}>{total ? t("store.pay", { price: money(total, cur) }) : t("store.create")}</Button></div>
      </form>
    </Card>
  );
}

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Renewing needs no login (a suspended customer cannot sign in): the username and the email of the order. */
function RenewCard() {
  const { t } = useTranslation();
  const [f, setF] = useState({ username: "", email: "" });
  const renew = useMutation({
    mutationFn: () => unwrap(api.POST("/store/renew", { body: f })),
    onSuccess: (r) => { window.location.href = r.checkout_url ?? `/store?order=${r.id}${storeSeller() ? `&seller=${encodeURIComponent(storeSeller()!)}` : ""}`; },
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

const fmtMB = (mb: number) => (mb >= 1024 ? `${+(mb / 1024).toFixed(1)} GB` : `${mb} MB`);

const LIMIT_ORDER = ["disk_mb", "bandwidth_mb", "mailboxes", "databases", "addon_domains", "ftp_accounts"];

/** Domain search: asks the public registries, and sells the endings the admin priced (ADR-0141). */
function DomainCard() {
  const { t } = useTranslation();
  const [name, setName] = useState(new URLSearchParams(window.location.search).get("domain") ?? "");
  const [email, setEmail] = useState("");
  const [years, setYears] = useState(1);
  const [holder, setHolder] = useState<Profile>({});
  const [code, setCode] = useState("");
  const h = (k: keyof Profile) => (e: { target: { value: string } }) => setHolder({ ...holder, [k]: e.target.value });
  const search = useMutation({ mutationFn: () => unwrap(api.GET("/store/domains/search", { params: { query: { name } } })) });
  const buy = useMutation({
    mutationFn: () => unwrap(api.POST("/store/domain-orders", { body: { domain: search.data?.domain ?? name, email, years, buyer: Object.values(holder).some(Boolean) ? holder : undefined, ref: storeRef(), ...(search.data?.transferable ? { transfer: true, auth_code: code } : {}) } })),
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
              : <Alert kind={r.transferable ? "info" : "error"}>{t(r.transferable ? "store.domainTransfer" : "store.domainTaken", { domain: r.domain, price: money(r.price_minor, r.currency) })}</Alert>}
          {(r.orderable || r.transferable) && (
            <form className="grid gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); buy.mutate(); }}>
              <Field id="d-email" label={t("store.email")}><Input id="d-email" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
              {r.transferable ? (
                <Field id="d-code" label={t("store.authCode")}><Input id="d-code" required autoComplete="off" maxLength={64} value={code} onChange={(e) => setCode(e.target.value.trim())} /></Field>
              ) : (
                <Field id="d-years" label={t("store.years")}>
                  <select id="d-years" className={selectClass} value={years} onChange={(e) => setYears(Number(e.target.value))}>
                    {[1, 2, 3, 5, 10].map((y) => <option key={y} value={y}>{y}</option>)}
                  </select>
                </Field>
              )}
              <fieldset className="grid gap-3 sm:col-span-3 sm:grid-cols-3">
                <legend className="text-sm font-medium">{t("store.holder")}</legend>
                <p className="text-xs text-slate-500 sm:col-span-3">{t("store.holderHelp")}</p>
                <Field id="d-hname" label={t("profile.name")}><Input id="d-hname" autoComplete="name" value={holder.name ?? ""} onChange={h("name")} /></Field>
                <Field id="d-hcompany" label={t("profile.company")}><Input id="d-hcompany" autoComplete="organization" value={holder.company ?? ""} onChange={h("company")} /></Field>
                <Field id="d-hphone" label={t("store.holderPhone")}><Input id="d-hphone" autoComplete="tel" placeholder="+1.5555551234" value={holder.phone ?? ""} onChange={h("phone")} /></Field>
                <Field id="d-haddress" label={t("profile.address")}><Input id="d-haddress" autoComplete="street-address" value={holder.address ?? ""} onChange={h("address")} /></Field>
                <Field id="d-hcity" label={t("profile.city")}><Input id="d-hcity" autoComplete="address-level2" value={holder.city ?? ""} onChange={h("city")} /></Field>
                <Field id="d-hregion" label={t("profile.region")}><Input id="d-hregion" autoComplete="address-level1" value={holder.region ?? ""} onChange={h("region")} /></Field>
                <Field id="d-hpostcode" label={t("profile.postcode")}><Input id="d-hpostcode" autoComplete="postal-code" value={holder.postcode ?? ""} onChange={h("postcode")} /></Field>
                <Field id="d-hcountry" label={t("profile.country")}><Input id="d-hcountry" autoComplete="country" maxLength={2} placeholder="DE" value={holder.country ?? ""} onChange={(e) => setHolder({ ...holder, country: e.target.value.toUpperCase() })} /></Field>
              </fieldset>
              <div className="flex items-end"><Button type="submit" disabled={buy.isPending}>{t("store.pay", { price: money(r.price_minor * (r.transferable ? 1 : years), r.currency) })}</Button></div>
              <div className="sm:col-span-3"><ErrorAlert error={buy.error} /></div>
            </form>
          )}
        </div>
      )}
    </Card>
  );
}

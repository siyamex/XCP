import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { CreditCard, Globe, Puzzle } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { ToolIcon } from "../components/ToolIcon";
import { Button, Card, Spinner } from "../components/ui";
import { REGISTRARS, RegistrarCard } from "./RegistrarCard";

function Tile({ icon, color, name, text, on, children }: { icon: typeof Globe; color: "blue" | "green" | "violet"; name: string; text: string; on?: boolean; children: ReactNode }) {
  const { t } = useTranslation();
  return (
    <Card className="flex flex-col gap-3 p-5">
      <div className="flex items-center gap-3">
        <ToolIcon icon={icon} color={color} />
        <h3 className="font-semibold">{name}</h3>
        {on && <span className="ml-auto rounded-full bg-green-100 px-2 py-0.5 text-xs font-medium text-green-800 dark:bg-green-900/40 dark:text-green-300">{t("market.connect.inUse")}</span>}
      </div>
      <p className="flex-1 text-sm text-slate-600 dark:text-slate-400">{text}</p>
      <div>{children}</div>
    </Card>
  );
}

/** Domain registrars and payment companies the store can use, and which are set (ADR-0264). Only the admins have registrars. */
export function ConnectTab() {
  const { t } = useTranslation();
  const isAdmin = useMe().data?.role === "admin";
  const q = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")), retry: false });
  const [open, setOpen] = useState<string>();
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const s = q.data;
  const kind = s.registrar?.kind ?? "";
  const has = (k: string) => !!s.gateways?.some((g) => g.kind === k && g.secret_set);
  const pay = [["stripe", "Stripe", s.stripe_key_set], ["paypal", "PayPal", s.paypal?.secret_set], ["mollie", "Mollie", has("mollie")], ["razorpay", "Razorpay", has("razorpay")]] as const;
  const guide = <a href="https://github.com/siyamex/XCP/blob/main/docs/guides/modules.md" target="_blank" rel="noreferrer" className="text-sm font-medium text-brand hover:underline">{t("market.develop.moduleGuide")}</a>;
  const grid = "grid gap-4 sm:grid-cols-2 lg:grid-cols-3";
  return (
    <>
      {isAdmin && <section className="space-y-4">
        <div><h2 className="text-lg font-semibold">{t("market.connect.registrars")}</h2><p className="text-sm text-slate-500">{t("market.connect.registrarsHelp")}</p></div>
        <div className={grid}>
          {REGISTRARS.map((r) => (
            <Tile key={r.id} icon={Globe} color="blue" name={r.name} text={t(`market.connect.${r.id}`)} on={kind === r.id}>
              <Button variant={kind === r.id ? "secondary" : "primary"} aria-expanded={open === r.id} onClick={() => setOpen(open === r.id ? undefined : r.id)}>{t(kind === r.id ? "market.connect.change" : "market.connect.connect")}</Button>
            </Tile>
          ))}
          <Tile icon={Puzzle} color="violet" name={t("market.connect.other")} text={t("market.connect.otherRegistrar")} on={kind === "bridge"}>{guide}</Tile>
        </div>
        {open && <RegistrarCard key={open} start={open} onSaved={() => setOpen(undefined)} />}
      </section>}
      <section className="space-y-4">
        <div><h2 className="text-lg font-semibold">{t("market.connect.payments")}</h2><p className="text-sm text-slate-500">{t("market.connect.paymentsHelp")}</p></div>
        <div className={grid}>
          {pay.map(([id, name, on]) => (
            <Tile key={id} icon={CreditCard} color="green" name={name} text={t(`market.connect.${id}`)} on={!!on}>
              <Link to="/billing" hash="settings"><Button variant={on ? "secondary" : "primary"}>{t(on ? "market.connect.change" : "market.connect.connect")}</Button></Link>
            </Tile>
          ))}
          <Tile icon={Puzzle} color="violet" name={t("market.connect.other")} text={t("market.connect.otherPayment")} on={s.gateways?.some((g) => !g.kind)}>{guide}</Tile>
        </div>
      </section>
    </>
  );
}

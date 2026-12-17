import { useParams } from "@tanstack/react-router";
import { Archive } from "lucide-react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { BrandFooter, BrandMark } from "../branding";
import { ListArchive } from "../components/ListArchive";
import { Card } from "../components/ui";

/** The public archive of a mailing list (ADR-0158): no sign-in; the panel answers only for a list whose owner made its archive public. */
export function PublicArchivePage() {
  const { t } = useTranslation();
  const { address } = useParams({ from: "/archives/$address" });
  return (
    <div className="mx-auto max-w-3xl space-y-6 p-4 sm:p-8">
      <BrandMark />
      <Card className="space-y-4">
        <h1 className="flex items-center gap-3 text-xl font-semibold">
          <span className="inline-flex h-9 w-9 items-center justify-center rounded-xl bg-emerald-50 text-emerald-500 ring-1 ring-emerald-100 dark:bg-emerald-400/15 dark:text-emerald-300 dark:ring-emerald-400/20"><Archive className="h-5 w-5" /></span>
          <span className="min-w-0 break-all">{t("lists.publicTitle", { address })}</span>
        </h1>
        <ListArchive queryKey={`public-${address}`}
          loadPage={(offset, limit) => unwrap(api.GET("/archives/{address}", { params: { path: { address }, query: { offset, limit } } }))}
          loadPost={(key) => unwrap(api.GET("/archives/{address}/{key}", { params: { path: { address, key } } }))} />
      </Card>
      <BrandFooter />
    </div>
  );
}

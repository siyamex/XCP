import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import en from "../locales/en.json";
import { allTools, matches, toolGroups } from "./tools";

const router = readFileSync(new URL("../router.tsx", import.meta.url), "utf8");
const pages = ["EmailPage", "WebServerCard", "WebStatusCard", "LogRotationCard", "CustomDirectives", "SslStorage", "MariaDBSettings", "ServerPages", "FirewallPage", "SpamCard", "FiltersCard", "DomainsPage", "WebSettingsCard", "DomainPHPCard", "ProtectedDirsCard", "DatabasesPage", "SshPage",
  "StatsPage", "SecurityPage", "TokensCard", "PasskeysCard", "SettingsPage", "BackupsPage", "SystemBackups", "BackupDestinations"]
  .map((p) => readFileSync(new URL(`../pages/${p}.tsx`, import.meta.url), "utf8")).join("\n");

describe("tools", () => {
  for (const role of ["admin", "reseller", "user"]) {
    it(`${role}: every tool has a label, a route and its card`, () => {
      const items = en.tools.items as Record<string, string>;
      const groups = en.tools.groups as Record<string, string>;
      for (const g of toolGroups(role)) {
        expect(groups[g.key], g.key).toBeTruthy();
        for (const t of g.tools) {
          expect(items[t.key], t.key).toBeTruthy();
          expect(router.includes(`path: "${t.to}"`), `${t.key}: route ${t.to}`).toBe(true);
          if (t.hash && t.hash !== "overview") expect(pages.includes(`id="${t.hash}"`), `${t.key}: #${t.hash}`).toBe(true);
        }
      }
    });
  }
  it("search finds by label, section and keywords", () => {
    const fw = allTools("user").find((t) => t.key === "forwarders")!;
    expect(matches(fw, "Forwarders", "Email", "forw")).toBe(true);
    expect(matches(fw, "Forwarders", "Email", "email alias")).toBe(true);
    expect(matches(fw, "Forwarders", "Email", "database")).toBe(false);
  });
});

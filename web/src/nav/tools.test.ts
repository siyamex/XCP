import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import en from "../locales/en.json";
import { allTools, currentPage, matches, pageGroups, subUserHas, toolFeatures, toolGroups } from "./tools";

const router = readFileSync(new URL("../router.tsx", import.meta.url), "utf8");
const pages = ["EmailPage", "MailImportCard", "MailStatsCard", "MailTraceCard", "MailPermissionsCard", "WebServerCard", "WebStatusCard", "LogRotationCard", "LanguagesCard", "HooksCard", "PHPExtensionsCard", "CustomDirectives", "SslStorage", "MariaDBSettings", "MySQLProcessesCard", "ServerPages", "FirewallPage", "SpamCard", "FiltersCard", "DomainsPage", "WebSettingsCard", "MaintenanceCard", "EnvCard", "PreviewCard", "DomainPHPCard", "ProtectedDirsCard", "DatabasesPage", "SshPage",
  "StatsPage", "SecurityPage", "TokensCard", "PasskeysCard", "SettingsPage", "BackupsPage", "SystemBackups", "BackupDestinations", "WebDiskCard", "CalendarCard", "PluginsPage", "SitePage"]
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
          if (t.hash && t.hash !== "overview") expect(pages.includes(`id="${t.hash}"`) || pages.includes(`{ id: "${t.hash}"`), `${t.key}: #${t.hash}`).toBe(true);
        }
      }
    });
  }
  // A sub-user's menu (ADR-0069): the pages of its areas and its own sign-in settings, nothing else.
  const everyArea = ["email", "dns", "websites", "databases", "stats", "security", "files", "ftp", "backups", "cron", "apps", "ssh"];
  it("a sub-user with every area still has no tile the server would refuse", () => {
    const hidden = allTools("user").filter((t) => !subUserHas(everyArea, t.to)).map((t) => t.key).sort();
    // Only what is the owner's alone: the team, the support tickets, the plan and its billing, and the pages of the account's own settings.
    expect(hidden).toEqual(["apiDocs", "branding", "myPlan", "team", "tickets"].filter((k) => hidden.includes(k)));
    expect(hidden).toContain("team");
  });
  it("a sub-user sees the tiles of its areas, and no others", () => {
    const keys = (areas: string[]) => allTools("user", areas).map((t) => t.key);
    expect(keys(["email"])).toContain("mailboxes");
    expect(keys(["email"])).not.toContain("fileManager");
    expect(keys(["email"])).not.toContain("databases");
    expect(keys(["email"])).not.toContain("team");
    expect(keys(["email"])).toContain("password"); // its own sign-in settings
    expect(keys(["files"])).toContain("fileManager");
    expect(keys(["files"])).not.toContain("mailboxes");
    expect(keys([])).toEqual(allTools("user", []).map((t) => t.key));
    expect(keys([]).every((k) => ["twofa", "password", "sessions", "apiTokens"].includes(k))).toBe(true);
    // An owner (no list) sees everything.
    expect(allTools("user").length).toBeGreaterThan(keys(everyArea).length);
    expect(toolGroups("user", ["email"]).every((g) => g.tools.length > 0)).toBe(true);
  });
  it("search finds by label, section and keywords", () => {
    const fw = allTools("user").find((t) => t.key === "forwarders")!;
    expect(matches(fw, "Forwarders", "Email", "forw")).toBe(true);
    expect(matches(fw, "Forwarders", "Email", "email alias")).toBe(true);
    expect(matches(fw, "Forwarders", "Email", "database")).toBe(false);
  });
});

describe("sidebar", () => {
  const files: Record<string, string> = { "/email": "EmailPage", "/domains": "DomainsPage", "/databases": "DatabasesPage", "/settings": "SettingsPage", "/files": "FilesPage", "/ssh": "SshPage",
    "/account/security": "SecurityPage", "/stats": "StatsPage", "/backups": "BackupsPage", "/services": "ServerPages", "/ssl": "SslPage", "/firewall": "FirewallPage", "/plugins": "PluginsPage", "/site": "SitePage", "/billing": "BillingPage" };
  for (const role of ["admin", "reseller", "user"]) {
    it(`${role}: has every page once, with a label`, () => {
      const pages = pageGroups(role).flatMap((g) => g.pages);
      expect(pages.map((p) => p.to).sort()).toEqual([...new Set(allTools(role).map((t) => t.to))].filter((p) => p !== "/").sort());
      const items = en.tools.items as Record<string, string>;
      for (const p of pages) expect(items[p.label], p.to).toBeTruthy();
    });
    it(`${role}: a link to a card opens the tab that has it`, () => {
      for (const tool of allTools(role)) {
        if (!tool.hash || tool.to === "/") continue;
        const src = readFileSync(new URL(`../pages/${files[tool.to]}.tsx`, import.meta.url), "utf8");
        const anchors = [...src.matchAll(/\{ id: "([a-z-]+)", label: t\("(?:site\.)?tabs\.\w+"\)(?:, cards: \[([^\]]*)\])?/g)].flatMap((m) => [m[1], ...(m[2] ?? "").split(",").map((c) => c.trim().replace(/"/g, ""))]);
        anchors.push(...(src.match(/const TABS = \[(.+?)\]/)?.[1]?.match(/\w+/g) ?? [])); // the billing page's own tabs
        expect(anchors, `${tool.to}#${tool.hash}`).toContain(tool.hash);
      }
    });
  }
  it("keeps the page of a section that its package or areas leave", () => {
    expect(pageGroups("user", ["email"]).flatMap((g) => g.pages.map((p) => p.to)).sort()).toEqual(["/account/security", "/email"]);
  });
  it("marks the page a path belongs to", () => {
    expect(currentPage(["/dns", "/dns/settings"], "/dns/abc")).toBe("/dns");
    expect(currentPage(["/dns", "/dns/settings"], "/dns/settings")).toBe("/dns/settings");
    expect(currentPage(["/accounts"], "/accounts-x")).toBeUndefined();
  });
});

describe("package features", () => {
  it("names only customer tools", () => {
    const keys = new Set(allTools("user").map((t) => t.key));
    expect(Object.keys(toolFeatures).filter((k) => !keys.has(k))).toEqual([]);
  });
  it("leaves out what the package lacks, and only for customers", () => {
    const keys = (f?: string[]) => allTools("user", undefined, false, f).map((t) => t.key);
    expect(keys(["email"])).not.toContain("redis");
    expect(keys(["email"])).toContain("forwarders");
    expect(keys(["redis"])).toContain("redis");
    expect(keys()).toContain("redis");
    expect(allTools("reseller", undefined, false, []).map((t) => t.key)).toContain("backups");
  });
});

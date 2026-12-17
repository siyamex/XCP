// Renders the README's icon tiles (docs/images/icons/*.svg) from the panel's own icons (lucide-react), in the panel's light tints, so the
// README looks like the app. Run from web/: node scripts/readme-icons.mjs
import { mkdirSync, writeFileSync } from "node:fs";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import * as L from "lucide-react";

// Tailwind's 50 / 100 / 500 shades: tile, ring, icon.
const tint = {
  sky: ["#f0f9ff", "#e0f2fe", "#0ea5e9"], orange: ["#fff7ed", "#ffedd5", "#f97316"], amber: ["#fffbeb", "#fef3c7", "#f59e0b"],
  green: ["#ecfdf5", "#d1fae5", "#10b981"], violet: ["#f5f3ff", "#ede9fe", "#8b5cf6"], rose: ["#fff1f2", "#ffe4e6", "#f43f5e"],
  indigo: ["#eef2ff", "#e0e7ff", "#6366f1"], teal: ["#f0fdfa", "#ccfbf1", "#14b8a6"], cyan: ["#ecfeff", "#cffafe", "#06b6d4"],
  pink: ["#fdf2f8", "#fce7f3", "#ec4899"], slate: ["#f8fafc", "#e2e8f0", "#64748b"],
};

// name -> [lucide icon, colour]
const icons = {
  secure: ["ShieldCheck", "green"], fast: ["Zap", "amber"], stack: ["Layers", "violet"], roles: ["Users", "sky"], api: ["Plug", "indigo"],
  tested: ["FlaskConical", "teal"], server: ["Server", "indigo"], accounts: ["UserCog", "sky"], packages: ["Package", "amber"], web: ["Globe", "sky"],
  mail: ["Mail", "orange"], dns: ["Network", "teal"], ssl: ["Lock", "green"], security: ["ShieldAlert", "rose"], backups: ["Archive", "green"],
  branding: ["Palette", "pink"], domains: ["Globe", "cyan"], apps: ["Download", "violet"], migration: ["Truck", "orange"], databases: ["Database", "green"],
  files: ["FolderOpen", "amber"], tools: ["Terminal", "slate"], account: ["KeyRound", "indigo"], store: ["ShoppingCart", "pink"], billing: ["Receipt", "amber"],
  nodes: ["Boxes", "teal"], sso: ["Fingerprint", "indigo"], plugins: ["Puzzle", "violet"], resellers: ["Handshake", "cyan"], customers: ["UserRound", "sky"],
};

const out = new URL("../../docs/images/icons/", import.meta.url);
mkdirSync(out, { recursive: true });
for (const [name, [icon, color]] of Object.entries(icons)) {
  const C = L[icon];
  if (!C) throw new Error(`no lucide icon ${icon}`);
  const [bg, ring, fg] = tint[color];
  // the icon at 24px, drawn in the middle of a 48px rounded tile
  const inner = renderToStaticMarkup(createElement(C, { size: 24, color: fg, strokeWidth: 1.9 }))
    .replace(/^<svg[^>]*>/, "").replace(/<\/svg>$/, "");
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="48" height="48" viewBox="0 0 48 48" fill="none">` +
    `<rect x="0.75" y="0.75" width="46.5" height="46.5" rx="14" fill="${bg}" stroke="${ring}" stroke-width="1.5"/>` +
    `<g transform="translate(12 12)" stroke="${fg}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" fill="none">${inner}</g></svg>\n`;
  writeFileSync(new URL(`${name}.svg`, out), svg);
}
console.log(Object.keys(icons).length, "icons");

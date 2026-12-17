# ADR-0156: A new look: a navy sidebar that can be hidden, light coloured icons

- Status: accepted
- Date: 2026-12-17
- Feature: UI (all pages), asked for with a reference picture

The look is changed in the shared pieces only, so every page follows without being edited one by one:

- **The shell** (`AppLayout`): the app fills the window (a first try floated it as a rounded panel on a sky-blue gradient; the owner asked for it to go).
  The sidebar is navy (`--color-nav`); the section of the current page is a lighter pill; the user (initial, name, role, sign out) is a card at its foot.
  **On wide screens the sidebar can be hidden** with the round button on its edge and brought back with the menu button in the header; the choice is
  kept in this browser (`localStorage` `xcp.nav.hidden`, read and written in try/catch), not in the profile.
  The header has pill-shaped search, theme and sign-out buttons. Small screens keep the drawer.
- **Icons**: every tool keeps its own colour from `nav/tools.tsx`, now as a light tint with the icon in that colour (`colors`) instead of white on a
  gradient; on the navy sidebar a light icon on a faint tint (`navColors`), and the small links have their icon in their colour (`navText`). The classes
  are literal so Tailwind keeps them.
- **Components** (`components/ui`): pill buttons, the brand blue a little brighter, rounder inputs (12px), cards (16px) and alerts.
- **Home**: a slim blue welcome strip (one line: the name, the role, the Tools / Overview switch as pills); rounder sections and a pill search.
- **The sidebar's scroll bar** is thin and faint on the navy (`.nav-scroll` in `index.css`: `scrollbar-width`, and `::-webkit-scrollbar` for older engines).

Dark mode keeps working: the same tints at 15% on dark. Resellers' branding (logo, colours in their CSS) applies as before.

Verified: `tsc`, `vitest`, and screenshots in headless Chrome against the laptop panel (home light and dark, the accounts list, the login page, a 390px
phone). Pages that draw their own controls were brought in line by one sweep of their class names (bordered inputs, selects and boxes 12px
  and `slate-200`, status chips as pills, code blocks rounder; 87 files, classes only), checked on server settings, packages, DNS, SSL and the
  firewall. Not verified: every one of the 104 pages by eye, a
screen reader pass, or a reseller's custom CSS on top of the new look. Left out: the photo of clouds and the floating panel of the reference
(asked to be removed). The sidebar hides and shows; checked in headless Chrome (hidden after the click, still hidden after a reload, back with the menu button).

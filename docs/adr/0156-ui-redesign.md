# ADR-0156: A new look: a panel on the sky, a navy sidebar, light coloured icons

- Status: accepted
- Date: 2026-12-17
- Feature: UI (all pages), asked for with a reference picture

The look is changed in the shared pieces only, so every page follows without being edited one by one:

- **The shell** (`AppLayout`): on wide screens the app is one white panel with 28px corners, floating on a sky-blue gradient with a faint dot grid
  (`index.css`, `background-attachment: fixed`). The panel uses `overflow-clip`, not `overflow-hidden`, so the sticky sidebar and header still stick.
  The sidebar is navy (`--color-nav`); the section of the current page is a lighter pill; the user (initial, name, role, sign out) is a card at its foot.
  The header has pill-shaped search, theme and sign-out buttons. Small screens keep the drawer.
- **Icons**: every tool keeps its own colour from `nav/tools.tsx`, now as a light tint with the icon in that colour (`colors`) instead of white on a
  gradient; on the navy sidebar a light icon on a faint tint (`navColors`), and the small links have their icon in their colour (`navText`). The classes
  are literal so Tailwind keeps them.
- **Components** (`components/ui`): pill buttons, the brand blue a little brighter, rounder inputs (12px), cards (16px) and alerts.
- **Home**: a blue gradient welcome card with the role and the Tools / Overview switch as pills; rounder sections and a pill search.

Dark mode keeps working: a navy-black sky and the same tints at 15% on dark. Resellers' branding (logo, colours in their CSS) applies as before.

Verified: `tsc`, `vitest`, and screenshots in headless Chrome against the laptop panel (home light and dark, the accounts list, the login page, a 390px
phone). Not verified: every one of the 104 pages by eye (pages with their own hand-made boxes keep their older, squarer corners until touched), a
screen reader pass, or a reseller's custom CSS on top of the new look. Left out: the sidebar's collapse button and the photo of clouds in the reference
(a gradient is used; no image is shipped).

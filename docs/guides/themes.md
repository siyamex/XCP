# Make a theme for the home page

A theme decides how a hosting provider's home page looks (panel: **Home page**, then **Themes**). What it says comes from the editor, and prices come from the store, so one theme works for every provider.

## Quick start

1. In the panel open **Home page → Themes** and press **Download** on the theme nearest to what you want.
2. Unpack the zip. Give it a new `id` and `name` in `theme.json`.
3. Change `style.css`.
4. Zip the files and upload the zip in the same tab. Admins can upload; resellers can then choose the theme.

Uploading a theme with the same `id` replaces it. Raise `version` each time, because browsers keep a version's files for long.

## Files

| File | |
|---|---|
| `theme.json` | Needed. |
| `style.css` | Needed. Loaded after the panel's `base.css`, which does the layout. |
| `home.html` | Optional. Replaces blocks of the page (see below). |
| pictures, fonts | Optional: png, jpg, webp, gif, svg, woff2, woff, ttf. Name them in `style.css` with a relative address, such as `url(dots.svg)`. |

`base.html` in the download is there to read. It is not used when you upload it.

A zip has at most 200 files and 5 MB. **Scripts are refused**, and a browser would not run them: the pages forbid all scripts, and pictures, styles and fonts from other servers.

```json
{
  "id": "my-theme",
  "name": "My theme",
  "version": "1.0.0",
  "author": "You",
  "description": "One line for the gallery.",
  "primary": "#4338ca",
  "accent": "#0ea5a4",
  "hero": "split"
}
```

`hero` is `split` (text beside a picture) or `center`.

## Colours and sizes

Set these in `:root` in `style.css`:

| Variable | |
|---|---|
| `--bg` `--tint` `--surface` | the page, a quiet band, a card |
| `--ink` `--muted` `--line` | text, quieter text, thin lines |
| `--radius` `--gap` `--width` `--shadow` | shapes and spacing |
| `--font` `--head` `--weight` | text letters, heading letters, heading weight |

The panel sets `--primary`, `--on-primary`, `--accent` and `--on-accent` from `theme.json` or from the colours the provider chose. The `--on-…` ones are readable text on those colours. Use the variables and never fixed colours, or the provider's own colours will not work.

## Changing the HTML

`home.html` is a [Go template](https://pkg.go.dev/html/template). Define a block with the name of one in `base.html` and yours is used in its place; the rest stays. This changes only the bottom of the page:

```html
{{define "footer"}}<footer class="bottom"><div class="wrap">
<p>{{.Footer}}</p>
<nav>{{range .FooterLinks}}<a href="{{.URL}}">{{.Label}}</a>{{end}}</nav>
</div></footer>{{end}}
```

Blocks: `head`, `header`, `footer`, `home`, `buttons`, `art`, `plans`, `domains`, `page`, `status`, `incident`.

The most used values: `.Kind` (`home`, `page`, `status`, `missing`), `.Name`, `.Title`, `.Logo`, `.Menu`, `.FooterLinks`, `.Footer`, `.Notice`, `.Sections`, `.Heading`, `.Body`, `.Status`, `.Login`, `.Store`, `.StatusURL`, and `.W`, the fixed words (`{{.W.sign_in}}`). Use `.W` and not your own English words, so that a provider can translate them. `{{icon "lock"}}` draws an icon.

If you replace `head`, keep the `BaseCSS` and `ThemeCSS` links and the `<style nonce="{{.Nonce}}">` element.

The panel tries every kind of page when you upload a theme, and tells you what is wrong. If a theme fails later, visitors see the default theme.

## The comparison table

A section of type `compare` is a table (`.compare table` in `base.css`). The base style uses the variables above, so most themes need nothing for it. On a phone it scrolls sideways inside its own box.

## Check before you share it

- A phone's width (390 px), and the menu there.
- A long plan name, a plan without a price, and no plans at all.
- The status page with a problem, and a text page.
- A right-to-left language: set the page's language to `ar`. Use `margin-inline-start`, not `margin-left`.

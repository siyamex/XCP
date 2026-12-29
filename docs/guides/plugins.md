# Writing a plugin for XCP

A plugin adds one to five pages to the panel's menu. It is a folder of plain web files: no build tools, no server code.
You can have one running in ten minutes.

If you need XCP to call *you* (take a payment, register a domain, deliver a product), write a [module](modules.md) instead.

## What a plugin can and cannot do

| It can | It cannot |
|---|---|
| show any HTML, CSS and JavaScript you ship with it | run code on the server |
| know the theme, the language and the role of the person | read the panel's cookies, pages or API |
| show a short message in the panel (`xcp.toast`) | contact any server (`connect-src 'none'`) |
| use forms in the page | load scripts, styles or fonts from elsewhere |

The page runs in a sandboxed frame without an origin, so a bad plugin cannot harm the panel or its customers. That fits
calculators, generators, checklists, help pages and price lists. Reading accounts from a plugin is not possible today.
If yours needs it, open an issue and describe the case.

Two things that surprise people:

- **Inline scripts do not run.** `<script>…</script>` and `onclick="…"` are blocked. Put the code in a `.js` file.
- **`localStorage` and cookies throw an error**, as the page has no origin.

## 1. Make the folder

```
hello/
  plugin.json
  index.html
  app.js
```

`plugin.json`:

```json
{
  "id": "hello",
  "name": "Hello",
  "version": "1.0.0",
  "description": "Says hello.",
  "author": "Your name",
  "entries": [{ "label": "Hello", "path": "index.html", "roles": ["admin", "reseller", "user"] }]
}
```

| Field | Rules |
|---|---|
| `id` | 2 to 31 lowercase letters, digits and dashes, starting with a letter. It never changes. |
| `name` | up to 40 characters |
| `version` | three numbers, like `1.2.0`. An update must be higher. |
| `description` | up to 300 characters |
| `author` | up to 40 characters |
| `entries` | 1 to 5 pages. `label` is the menu text (up to 40 characters), `path` an `.html` file, `roles` who sees it: `admin`, `reseller`, `user`. |

Other fields are refused.

`index.html`:

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Hello</title>
  <script src="xcp-sdk.js"></script>
  <script src="app.js" defer></script>
</head>
<body>
  <h1 id="title">Hello</h1>
  <button id="b">Say hello</button>
</body>
</html>
```

`app.js`:

```js
xcp.onready = function () {
  document.getElementById("title").textContent = "Hello, " + xcp.role;
};
document.getElementById("b").addEventListener("click", function () {
  xcp.toast("Hello from my plugin");
});
```

## 2. The SDK

Load `xcp-sdk.js` before your own script. The panel provides it: do not ship a file of that name.

| | |
|---|---|
| `xcp.onready` | your function, called once the values below are known |
| `xcp.theme` | `"light"` or `"dark"`; also `data-theme` on `<html>`, for your CSS |
| `xcp.role` | `"admin"`, `"reseller"` or `"user"` |
| `xcp.locale` | the language, like `"en"` |
| `xcp.toast(text)` | shows a message in the panel, up to 200 characters |

## 3. Pack and try it

From inside the folder, so that `plugin.json` is at the top of the archive:

```sh
cd hello
tar czf ../hello.tar.gz plugin.json index.html app.js
```

In the panel, as an admin: **Marketplace → Installed → Install or update a plugin**, choose the file, then **Switch on**. It is in
the menu under *Plugins*. For each new try, raise `version` or uninstall the old one first.

If the page stays empty, look at the browser's console: a message about *Content Security Policy* means an inline script or
a file from another site.

Limits: 5 MB packed, 20 MB unpacked, 10 MB a file, 500 files. Allowed kinds: `html htm js mjs css json txt md png jpg jpeg gif webp
svg ico woff woff2 ttf map`. Names use letters, digits, dots, dashes and underscores. Links are refused.

## 4. Check it before you share it

- Try it in the light and the dark theme, and on a phone's width.
- Use it with the keyboard only. Every field needs a label.
- Put text into the page with `textContent`, not `innerHTML`.
- If it writes a configuration for people to copy, test that configuration on a real server.

## 5. Put it in the marketplace

The marketplace is the folder [`marketplace/plugins/`](../../marketplace/plugins) of this repository. It is part of every release, so
a server never downloads plugins from strangers.

1. Fork the repository and copy your folder to `marketplace/plugins/<id>/`. The folder's name must be the `id`.
2. Run `go test ./internal/plugins`. It installs every plugin of the folder and refuses inline scripts and files from other sites.
3. Open a pull request. Say what the plugin is for and add a screenshot.

We look at: does it do what it says, can everyone read the code (no minified files unless the source is there too), is it
under a licence that fits the AGPL-3.0, and does it need nothing from outside. After the merge it is in the next release,
under **Marketplace → Browse**. To update it, send another pull request with a higher `version`.

Two complete examples: [`email-records`](../../marketplace/plugins/email-records) and [`htaccess`](../../marketplace/plugins/htaccess).

A plugin does not have to be in the marketplace. You can give the `.tar.gz` to anyone, and their admin can upload it.

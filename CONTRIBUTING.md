# Contributing to XCP

Thank you for helping. Small pull requests are the easiest to review.

| You want to | Go to |
|---|---|
| add a page or a small tool to the panel | [Writing a plugin](docs/guides/plugins.md), the easiest start |
| connect a payment gateway, a registrar or a product | [Writing a module](docs/guides/modules.md) |
| connect another billing system | a folder in `integrations/`, see below |
| add an app to the app installer | a file in `internal/appinstall/recipes/`: copy one that is close to yours |
| fix or change the panel | the [plan](docs/plan/), the [working rules](MASTER_PROMPT.md) and the [decisions](docs/adr/) |
| report a security problem | [SECURITY.md](SECURITY.md), not a public issue |

## Steps

1. For anything bigger than a fix, open an issue first, so no work is wasted.
2. Fork, make a branch, make the change with a test.
3. Run the checks:

   ```sh
   (cd web && npm ci && npm run build && npx tsc --noEmit -p . && npx vitest run)
   go test ./...
   ```

   Build the web part first: the Go code includes it. Go and Node versions are in `go.mod` and `.github/workflows/`.
4. Open a pull request. Say what it changes for the person using the panel, and what you tested it on.

## A module for a billing system

`integrations/whmcs/` and `integrations/fossbilling/` are the examples. Lay the files out as they are copied into the billing
system, add a `README.md` with numbered steps, and talk to the panel over its API with a token of scope *write*, so it
works for admins and resellers alike. To offer it for download in the panel, add the folder to `integrations/embed.go`, its
name to `downloadIntegration` in `internal/httpapi`, and a card to `web/src/pages/PluginsPage.tsx`.

## Licence

XCP is under the AGPL-3.0. By opening a pull request you agree that your change is under it too.

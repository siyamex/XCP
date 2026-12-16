# ADR-0146: API v1 freeze

- Status: accepted
- Date: 2026-12-16
- Feature: roadmap P4 "API v1 freeze with a compatibility promise"

`info.version` of the spec is now 1.0.0 and [docs/api-compatibility.md](../api-compatibility.md) states what v1 will and will not change. A test keeps the promise
honest for the part that can be checked mechanically: `api/v1-baseline.txt` records the 552 operations (method, path, operationId, success codes) that v1 starts
with, and `TestAPIv1StaysCompatible` fails when one disappears, is renamed or loses a success code. It does **not** diff request and response schemas (a
removed field or a new required one passes), so reviewers still have to look; a schema-level check would need an OpenAPI diff tool and is not done.
Operations added after this point do not need to be in the baseline to pass; they are added to it by the update command so the next removal is caught.

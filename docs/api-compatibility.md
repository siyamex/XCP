# API v1 compatibility promise

The REST API in `api/openapi.yaml` (served under `/api/v1`) is **frozen as v1** (ADR-0146). Within v1:

**We will not**
- remove an operation, rename its `operationId`, change its method or path;
- remove a success status code an operation answers with;
- remove a field from a response, or make an optional request field required;
- change the meaning of a field, an enum value or an error `code` that is documented;
- make a request that worked start to need more privilege.

**We may**
- add operations, optional request fields, response fields and enum values (clients must ignore what they do not know);
- add new error `code`s for new situations, and new status codes for failures;
- fix a behaviour that contradicted the documentation;
- tighten validation that was a security problem (it is announced in the changelog).

**How it is enforced.** `api/v1-baseline.txt` lists every operation v1 had, with its success codes. `go test ./internal/httpapi` (`TestAPIv1StaysCompatible`)
fails when one is gone, renamed or answers with fewer success codes. New operations are added to the baseline with
`XCP_UPDATE_API_BASELINE=1 go test ./internal/httpapi -run TestAPIv1StaysCompatible` (it only ever adds lines). The test does **not** compare request or response schemas: a
removed field is caught by review, not by the test.

**Deprecation.** An operation to be replaced is marked `deprecated: true` in the spec for at least one minor release (and named in the changelog) before it is
removed in a future **v2**, served next to v1 under `/api/v2`. Nothing is removed inside v1.

**Not covered.** The agent's gRPC protocol (internal), the CLI `xcpctl` output text, the web UI, the plugin frame protocol while it is marked experimental, and
operations whose description says "unstable".

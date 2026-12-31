import createClient, { type Middleware } from "openapi-fetch";
import type { components, paths } from "./schema";

export type Problem = components["schemas"]["Problem"];
export type Me = components["schemas"]["Me"];
export type Session = components["schemas"]["Session"];

/** The server could not be reached. */
export class NetworkError extends Error {}

/** What the web server answers while the panel restarts. */
const gone = (status: number) => status >= 502 && status <= 504;

/** fetch that asks again for a moment when a read fails on the way: a lost connection, or the panel restarting. */
export async function patientFetch(request: Request, waits = [400, 1500]): Promise<Response> {
  for (let i = 0; ; i++) {
    const last = i >= waits.length || request.method !== "GET" || request.signal.aborted;
    try {
      const r = await fetch(request.clone());
      if (last || !gone(r.status) || r.headers.get("Content-Type")?.includes("problem+json")) return r;
    } catch (e) {
      if (!(e instanceof TypeError)) throw e;
      if (last) throw new NetworkError(e.message);
    }
    await new Promise((done) => setTimeout(done, waits[i]));
  }
}

/** An API error with the stable machine-readable code from problem+json. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly problem?: Problem;

  constructor(status: number, problem?: Problem) {
    super(problem?.detail ?? problem?.title ?? `HTTP ${status}`);
    this.status = status;
    this.code = problem?.code ?? (gone(status) ? "network" : "unknown");
    this.problem = problem;
  }
}

// The CSRF token comes from the login response and from GET /me. It is kept
// in memory only (never in storage), and sent on every state-changing request.
let csrfToken = "";
export function setCsrfToken(token: string) {
  csrfToken = token;
}

/** The CSRF token, for requests made outside this client (file uploads). */
export function getCsrfToken() {
  return csrfToken;
}

const csrfMiddleware: Middleware = {
  onRequest({ request }) {
    if (request.method !== "GET" && request.method !== "HEAD" && csrfToken) {
      request.headers.set("X-CSRF-Token", csrfToken);
    }
    return request;
  },
};

export function makeClient(opts: { fetch?: typeof fetch; baseUrl?: string } = {}) {
  const client = createClient<paths>({
    baseUrl: opts.baseUrl ?? "/api/v1",
    credentials: "same-origin",
    fetch: opts.fetch ?? ((r: Request) => patientFetch(r)),
  });
  client.use(csrfMiddleware);
  return client;
}

export const api = makeClient();

/** Returns data or throws ApiError, so React Query sees failures as errors. */
export async function unwrap<T>(
  call: Promise<{ data?: T; error?: unknown; response: Response }>,
): Promise<T> {
  const { data, error, response } = await call;
  if (!response.ok) {
    throw new ApiError(response.status, error as Problem | undefined);
  }
  return data as T;
}

import { afterEach, expect, test, vi } from "vitest";
import { errorKey } from "../auth";
import { NetworkError, patientFetch } from "./client";

afterEach(() => vi.unstubAllGlobals());
const answers = (...l: (number | Error)[]) => {
  const f = vi.fn(() => {
    const x = l.shift() ?? 200;
    return x instanceof Error ? Promise.reject(x) : Promise.resolve(new Response(null, { status: x }));
  });
  vi.stubGlobal("fetch", f);
  return f;
};
const url = "http://panel.test/api/v1/me";
const lost = () => new TypeError("Failed to fetch");

test("a read is asked again after a lost connection and while the panel restarts", async () => {
  const f = answers(lost(), 503);
  expect((await patientFetch(new Request(url), [0, 0])).status).toBe(200);
  expect(f).toHaveBeenCalledTimes(3);
});

test("a change is sent once only", async () => {
  const f = answers(lost());
  await expect(patientFetch(new Request(url, { method: "POST" }), [0, 0])).rejects.toBeInstanceOf(NetworkError);
  expect(f).toHaveBeenCalledTimes(1);
});

test("only a lost connection is called one", () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  expect(errorKey(new NetworkError("x"))).toBe("network");
  expect(errorKey(lost())).toBe("network");
  expect(errorKey(new TypeError("Cannot read properties of undefined (reading 'items')"))).toBe("unknown");
});

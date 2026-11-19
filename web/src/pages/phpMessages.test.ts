import { describe, expect, it } from "vitest";
import { phpMessages } from "./StatsPage";

describe("phpMessages", () => {
  it("splits Apache's PHP lines into one message each, with the time", () => {
    const line = "[Thu Nov 19 11:13:31.195580 2026] [proxy_fcgi:error] [pid 1] [client 127.0.0.1:1] AH01071: Got error 'PHP message: PHP Warning:  a in /x.php on line 1; PHP message: PHP Warning:  b in /x.php on line 2'";
    expect(phpMessages([line])).toEqual([
      "[Thu Nov 19 11:13:31.195580 2026] PHP Warning:  a in /x.php on line 1",
      "[Thu Nov 19 11:13:31.195580 2026] PHP Warning:  b in /x.php on line 2",
    ]);
  });
  it("keeps other lines as they are", () => {
    expect(phpMessages(["plain"])).toEqual(["plain"]);
  });
});

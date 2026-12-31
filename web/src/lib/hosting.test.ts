import { expect, it } from "vitest";
import { cleanDomain, placeDomain, suggestUsername } from "./hosting";

it("reads a pasted address as a domain", () => {
  expect(cleanDomain(" https://www.Example.com/shop?x=1 ")).toBe("example.com");
  expect(cleanDomain("example.com:8080")).toBe("example.com");
  expect(cleanDomain("www.com")).toBe("www.com");
});

it("suggests a username the server takes", () => {
  expect(suggestUsername("my-shop.example.com")).toBe("myshop");
  expect(suggestUsername("123go.com")).toBe("go");
  expect(suggestUsername("averyveryverylongname.com")).toHaveLength(16);
  expect(suggestUsername("")).toBe("");
});

it("tells a subdomain from a domain", () => {
  const own = [{ name: "a.com" }, { name: "shop.a.com" }];
  expect(placeDomain("blog", own)).toMatchObject({ name: "blog.a.com", parent: own[0], label: "blog" });
  expect(placeDomain("new.shop.a.com", own)).toMatchObject({ parent: own[1], label: "new" });
  expect(placeDomain("*.a.com", own)).toMatchObject({ name: "*.a.com", label: "*" });
  expect(placeDomain("nota.com", own)).toEqual({ name: "nota.com", parent: undefined, label: "nota.com" });
});

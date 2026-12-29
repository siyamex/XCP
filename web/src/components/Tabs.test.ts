import { expect, it } from "vitest";
import { tabFor, type Tab } from "./Tabs";

it("finds the tab of an address: a tab before a card of the same name", () => {
  const tabs: Tab[] = [{ id: "a", label: "A", cards: ["b", "x"], content: null }, { id: "b", label: "B", content: null }];
  expect(tabFor(tabs, "b")).toBe("b");
  expect(tabFor(tabs, "x")).toBe("a");
  expect(tabFor(tabs, "none")).toBeUndefined();
  expect(tabFor(tabs, "")).toBeUndefined();
});

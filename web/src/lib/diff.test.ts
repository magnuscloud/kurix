import { describe, expect, it } from "vitest";
import { changedKeys } from "./diff";

describe("changedKeys", () => {
  it("finds rows whose signature changed or that are new", () => {
    const before = new Map([["a", "Healthy"], ["b", "Warning"]]);
    const after = new Map([["a", "Critical"], ["b", "Warning"], ["c", "Healthy"]]);
    expect([...changedKeys(before, after)].sort()).toEqual(["a", "c"]);
  });
  it("returns nothing when nothing changed", () => {
    const m = new Map([["a", "x"]]);
    expect(changedKeys(m, new Map(m)).size).toBe(0);
  });
});

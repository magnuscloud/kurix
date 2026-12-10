import { describe, expect, it } from "vitest";
import { cellTone, groupTypes, logTone, pushLines, visibleColumns } from "./explore";
import type { ResourceType } from "./types";

const t = (id: string, kind: string, custom = false, group = ""): ResourceType => ({
  id, kind, group, version: "v1", resource: id.split(".")[0], namespaced: true, custom,
});

describe("cellTone", () => {
  it("colours status words", () => {
    expect(cellTone("Status", "Running")).toBe("ok");
    expect(cellTone("Status", "CrashLoopBackOff")).toBe("bad");
    expect(cellTone("Status", "Pending")).toBe("warn");
    expect(cellTone("Name", "CrashLoopBackOff")).toBe("");
  });
  it("compares ready counts", () => {
    expect(cellTone("Ready", "2/2")).toBe("ok");
    expect(cellTone("Ready", "1/2")).toBe("warn");
    expect(cellTone("Ready", "0/2")).toBe("bad");
    expect(cellTone("Ready", "False")).toBe("bad");
  });
});

describe("groupTypes", () => {
  const types = [t("pods", "Pod"), t("certificates.cert-manager.io", "Certificate", true, "cert-manager.io")];
  it("puts built-in types first, custom ones under their group", () => {
    const g = groupTypes(types, "");
    expect(g.map((x) => x.title)).toEqual(["Built-in", "cert-manager.io"]);
  });
  it("filters by kind", () => {
    expect(groupTypes(types, "cert").flatMap((g) => g.types.map((x) => x.id))).toEqual(["certificates.cert-manager.io"]);
  });
});

describe("logs", () => {
  it("tones lines by level", () => {
    expect(logTone("2026 ERROR boom")).toBe("log-bad");
    expect(logTone("2026 WARN slow")).toBe("log-warn");
    expect(logTone("2026 INFO ok")).toBe("");
  });
  it("keeps the newest lines", () => {
    expect(pushLines(["a", "b"], ["c", "d"], 3)).toEqual(["b", "c", "d"]);
  });
  it("hides wide columns until asked", () => {
    const cols = [{ name: "Name" }, { name: "Node", priority: 1 }];
    expect(visibleColumns(cols, false)).toHaveLength(1);
    expect(visibleColumns(cols, true)).toHaveLength(2);
  });
});

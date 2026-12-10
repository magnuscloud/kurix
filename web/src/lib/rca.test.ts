import { describe, expect, it } from "vitest";
import { findingTarget, rcaPath, reportURL } from "./api";

describe("RCA links", () => {
  it("maps a diagnosable finding to its workload", () => {
    expect(findingTarget({ kind: "Deployment", name: "application-dev/payment-service" })).toEqual({
      kind: "Deployment",
      namespace: "application-dev",
      name: "payment-service",
    });
    expect(findingTarget({ kind: "Node", name: "ip-10-0-3-31" })).toBeUndefined();
    expect(findingTarget({ kind: "PersistentVolumeClaim", name: "ns/data" })).toBeUndefined();
  });

  it("builds page and report URLs", () => {
    const t = { kind: "Job", namespace: "analytics", name: "ledger-reconcile-1" };
    expect(rcaPath(t)).toBe("/rca/analytics/Job/ledger-reconcile-1");
    expect(reportURL("pdf", t)).toBe("/api/v1/report?format=pdf&namespace=analytics&kind=Job&name=ledger-reconcile-1");
    expect(reportURL("md")).toBe("/api/v1/report?format=md");
  });
});

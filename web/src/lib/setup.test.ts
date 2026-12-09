import { describe, expect, it } from "vitest";
import { byAccount, choiceProblem, endpointLabel, initialChoice, looksLikeRegion, looksLikeStartUrl, parseRegions } from "./setup";
import type { Cluster } from "./types";

const base: Cluster = {
  id: "111/eu-west-1/pay",
  accountId: "111",
  accountName: "prod",
  role: "ReadOnlyAccess",
  region: "eu-west-1",
  name: "pay",
  endpoint: "https://x.eks.amazonaws.com",
  publicAccess: false,
  privateAccess: true,
  recommended: "ssm",
  bastions: [{ id: "i-0aaaaaaaaaaaaaaa1", name: "bastion", state: "running", sameVpc: true, ssm: "Online", reason: "", score: 180 }],
};

describe("setup helpers", () => {
  it("parses region lists", () => {
    expect(parseRegions("eu-west-1, us-east-1  EU-WEST-1;ap-south-1")).toEqual(["eu-west-1", "us-east-1", "ap-south-1"]);
    expect(looksLikeRegion("eu-west-1")).toBe(true);
    expect(looksLikeRegion("Ireland")).toBe(false);
  });

  it("checks start URLs", () => {
    expect(looksLikeStartUrl("https://acme.awsapps.com/start")).toBe(true);
    expect(looksLikeStartUrl("http://acme.awsapps.com/start")).toBe(false);
    expect(looksLikeStartUrl("acme")).toBe(false);
  });

  it("labels endpoints", () => {
    expect(endpointLabel(base).label).toBe("Private");
    expect(endpointLabel({ ...base, publicAccess: true, publicCidrs: ["0.0.0.0/0"] }).label).toBe("Public + private");
    expect(endpointLabel({ ...base, publicAccess: true, publicCidrs: ["10.0.0.0/8"] }).tone).toBe("warning");
  });

  it("starts from the recommendation or the saved choice", () => {
    expect(initialChoice(base)).toEqual({ id: base.id, access: "ssm", bastion: "i-0aaaaaaaaaaaaaaa1", selected: true });
    expect(initialChoice({ ...base, recommended: "unreachable", bastions: [] }).selected).toBe(false);
    expect(initialChoice({ ...base, configured: true, access: "direct" }).access).toBe("direct");
  });

  it("explains choices that cannot be configured", () => {
    expect(choiceProblem(base, { id: base.id, access: "ssm" })).toMatch(/bastion/);
    expect(choiceProblem(base, { id: base.id, access: "ssm", bastion: "bad" })).toMatch(/instance ID/);
    expect(choiceProblem(base, { id: base.id, access: "ssm", bastion: "i-0aaaaaaaaaaaaaaa1" })).toBe("");
    expect(choiceProblem(base, { id: base.id })).toMatch(/Direct or SSM/);
  });

  it("groups by account", () => {
    const groups = byAccount([base, { ...base, id: "2", name: "b" }, { ...base, id: "3", accountId: "222", accountName: "dev" }]);
    expect(groups.map(([k, v]) => [k, v.length])).toEqual([
      ["prod (111)", 2],
      ["dev (222)", 1],
    ]);
  });
});

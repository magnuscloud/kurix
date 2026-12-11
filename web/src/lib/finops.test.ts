import { describe, expect, it } from "vitest";
import { computeSplit, cores, efficiencyTone, overridesText, parseOverrides, pct, usd } from "./finops";

describe("finops helpers", () => {
  it("formats money", () => {
    expect(usd(12.5)).toBe("$12.50");
    expect(usd(1234.4)).toBe("$1,234");
    expect(usd(0)).toBe("$0.00");
  });
  it("formats percent and cores", () => {
    expect(pct(43.4)).toBe("43%");
    expect(pct(-1)).toBe("-");
    expect(cores(0.25)).toBe("250m");
    expect(cores(2)).toBe("2");
  });
  it("splits compute into 100", () => {
    const s = computeSplit(90, 110, 400);
    expect(s.used + s.idle + s.unallocated).toBeCloseTo(100);
    expect(computeSplit(0, 0, 0)).toEqual({ used: 0, idle: 0, unallocated: 0 });
  });
  it("tones efficiency", () => {
    expect(efficiencyTone(-1)).toBe("unknown");
    expect(efficiencyTone(10)).toBe("critical");
    expect(efficiencyTone(45)).toBe("warning");
    expect(efficiencyTone(80)).toBe("healthy");
  });
  it("parses price overrides", () => {
    expect(parseOverrides("m5.xlarge=0.2, t3.large 0.1")).toEqual({ "m5.xlarge": 0.2, "t3.large": 0.1 });
    expect(parseOverrides("")).toEqual({});
    expect(parseOverrides("nonsense=abc")).toBeNull();
    expect(overridesText({ a: 1 })).toBe("a=1");
  });
});

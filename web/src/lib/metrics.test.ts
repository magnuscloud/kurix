import { describe, expect, it } from "vitest";
import { byteTicks, domain, formatValue, linePath, nearLimit, nearest, niceTicks, targetOf, type MetricChart } from "./metrics";

describe("formatValue", () => {
  it("formats each unit", () => {
    expect(formatValue("cores", 0.25)).toBe("250m");
    expect(formatValue("cores", 1.5)).toBe("1.5");
    expect(formatValue("bytes", 512 * 1024 * 1024)).toBe("512 MiB");
    expect(formatValue("bytesPerSec", 2048)).toBe("2 KiB/s");
    expect(formatValue("percent", 37.456)).toBe("37.5%");
    expect(formatValue("count", 3)).toBe("3");
  });
});

describe("ticks", () => {
  it("covers the maximum with round values", () => {
    expect(niceTicks(0.9)).toEqual([0, 0.5, 1]);
    expect(niceTicks(100)).toEqual([0, 50, 100]);
    expect(niceTicks(0)).toEqual([0, 1]);
  });
  it("uses binary steps for bytes", () => {
    const t = byteTicks(600 * 1024 * 1024);
    expect(t[0]).toBe(0);
    expect(t[t.length - 1]).toBeGreaterThanOrEqual(600 * 1024 * 1024);
  });
});

describe("domain and paths", () => {
  it("spans all series and breaks lines at gaps", () => {
    const d = domain([{ name: "a", points: [[10, 1], [20, 3]] }, { name: "limit", kind: "limit", points: [[10, 5], [20, 5]] }], "cores");
    expect([d.x0, d.x1]).toEqual([10, 20]);
    expect(d.y1).toBeGreaterThanOrEqual(5);
    const p = linePath([[0, 1], [10, 1], [100, 1]], (t) => t, (v) => v, 30);
    expect(p).toBe("M0.0,1.0L10.0,1.0M100.0,1.0");
  });
  it("finds the nearest point only when it is close", () => {
    const pts: [number, number][] = [[0, 1], [60, 2]];
    expect(nearest(pts, 50, 60)).toEqual([60, 2]);
    expect(nearest(pts, 1000, 60)).toBeUndefined();
  });
});

describe("targetOf", () => {
  it("maps described objects to chart scopes", () => {
    expect(targetOf("Node", "", undefined, "n1")).toEqual({ scope: "node", name: "n1" });
    expect(targetOf("Pod", "", "ns", "p")).toEqual({ scope: "pod", namespace: "ns", name: "p" });
    expect(targetOf("Deployment", "apps", "ns", "d")).toEqual({ scope: "workload", kind: "Deployment", namespace: "ns", name: "d" });
    expect(targetOf("Secret", "", "ns", "s")).toBeUndefined();
  });
});

describe("nearLimit", () => {
  it("reports how close the peak came to the limit", () => {
    const c = {
      series: [
        { name: "app", points: [[0, 100], [1, 480]] },
        { name: "limit", kind: "limit", points: [[0, 500], [1, 500]] },
      ],
    } as MetricChart;
    expect(nearLimit(c)).toEqual({ ratio: 0.96, series: "app" });
  });
});

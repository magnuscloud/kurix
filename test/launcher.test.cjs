// Tests for the kurix.cjs launcher. Run: node --test test/launcher.test.cjs
"use strict";

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { parseUiArgs, needsBuild, DEFAULT_PORT } = require("../kurix.cjs");

test("ui defaults", () => {
  assert.deepStrictEqual(parseUiArgs([]), { port: DEFAULT_PORT, browser: true, passthrough: [] });
});

test("ui options", () => {
  const o = parseUiArgs(["--port", "9200", "--no-browser", "--demo", "--context", "dev-eks", "--kubeconfig=/tmp/k"]);
  assert.strictEqual(o.port, 9200);
  assert.strictEqual(o.browser, false);
  assert.deepStrictEqual(o.passthrough, ["--demo", "--context", "dev-eks", "--kubeconfig=/tmp/k"]);
  assert.strictEqual(parseUiArgs(["--port=9300"]).port, 9300);
});

test("ui rejects bad input", () => {
  assert.match(parseUiArgs(["--port", "70000"]).error, /between 1 and 65535/);
  assert.match(parseUiArgs(["--bogus"]).error, /unknown option/);
  assert.match(parseUiArgs(["--context"]).error, /needs a value/);
});

test("needsBuild compares binary age with sources", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "kurix-"));
  fs.mkdirSync(path.join(root, "internal"));
  const src = path.join(root, "internal", "a.go");
  const bin = path.join(root, "kurix");
  fs.writeFileSync(src, "package a");
  assert.strictEqual(needsBuild(root, bin), true, "missing binary");

  fs.writeFileSync(bin, "");
  const old = new Date(Date.now() - 60_000);
  fs.utimesSync(src, old, old);
  assert.strictEqual(needsBuild(root, bin), false, "binary newer than sources");

  const future = new Date(Date.now() + 60_000);
  fs.utimesSync(src, future, future);
  assert.strictEqual(needsBuild(root, bin), true, "source changed");
  fs.rmSync(root, { recursive: true, force: true });
});

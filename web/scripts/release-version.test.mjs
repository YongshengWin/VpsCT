import { test } from "node:test";
import assert from "node:assert/strict";
import { buildKind, compareVersions, newerRelease } from "../src/lib/release-version.ts";

test("development builds are recognised", () => {
  for (const v of ["dev", "", "abc1234", "abc1234-dirty", "v0.1.10-3-gabc1234", "v0.1.10-3-gabc1234-dirty", "v0.1.10-pre-12-g0123456789ab", "v0.1.10-dirty", "v0.1"]) {
    assert.equal(buildKind(v), "development", v);
  }
  assert.equal(buildKind("v0.1.10"), "release");
  assert.equal(buildKind("v0.1.10 (abcdef1)"), "release");
  for (const v of ["v0.1.10-pre", "v0.1.10-rc.1", "v0.1.999-ci"]) assert.equal(buildKind(v), "prerelease", v);
});

test("release tags follow semantic version precedence", () => {
  const ordered = ["v0.1.9", "v0.1.10-alpha", "v0.1.10-alpha.1", "v0.1.10-pre", "v0.1.10-pre.2", "v0.1.10-pre.10", "v0.1.10-rc.1", "v0.1.10", "v0.1.11-pre", "v0.2.0", "v1.0.0"];
  ordered.forEach((a, i) => ordered.forEach((b, j) => assert.equal(compareVersions(a, b), Math.sign(i - j), `${a} ${b}`)));
  assert.equal(compareVersions("dev", "v0.1.10"), null);
});

test("upgrade is offered only for a newer release tag", () => {
  assert.ok(newerRelease("v0.1.10", "v0.1.10-pre"));
  assert.ok(newerRelease("v0.1.11-pre.2", "v0.1.11-pre.1"));
  assert.ok(newerRelease("v0.1.11-pre.1", "v0.1.10 (abcdef1)"));
  assert.ok(!newerRelease("v0.1.10", "v0.1.10"));
  assert.ok(!newerRelease("v0.1.10", "v0.1.11-pre.1"));
  // Never compared: the panel offers an explicit install with a preflight instead.
  assert.ok(!newerRelease("v0.1.10", "v0.1.10-3-gabc1234-dirty"));
  assert.ok(!newerRelease("v0.1.10", "dev"));
  assert.ok(!newerRelease("v9.9.9", "abc1234"));
});

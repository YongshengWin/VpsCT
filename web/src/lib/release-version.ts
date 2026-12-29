// Mirrors internal/maintenance/version.go. The server's `build` field is the
// authority; these helpers only order release tags and cover older servers.
export type BuildKind = "release" | "prerelease" | "development";

const tagPattern = /^v(\d+)\.(\d+)\.(\d+)(?:-([A-Za-z0-9][A-Za-z0-9.-]*))?$/;
// git describe output, an uncommitted tree, a bare commit or "dev".
const describeSuffix = /(-\d+-g[0-9a-f]{7,40}(-dirty)?|-dirty)$/;

function canonical(value: string) {
  return value.trim().replace(/ \([^)]*\)$/, "");
}

export function buildKind(value: string): BuildKind {
  const version = canonical(value);
  if (!tagPattern.test(version) || describeSuffix.test(version)) return "development";
  return version.includes("-") ? "prerelease" : "release";
}

function compareNumeric(a: string, b: string) {
  const x = a.replace(/^0+/, ""), y = b.replace(/^0+/, "");
  if (x.length !== y.length) return x.length < y.length ? -1 : 1;
  return x < y ? -1 : x > y ? 1 : 0;
}

// Semantic version precedence; null when either value is not a release tag.
export function compareVersions(a: string, b: string): number | null {
  const x = tagPattern.exec(canonical(a)), y = tagPattern.exec(canonical(b));
  if (!x || !y) return null;
  for (let i = 1; i <= 3; i++) {
    const c = compareNumeric(x[i], y[i]);
    if (c) return c;
  }
  const p = x[4] ?? "", q = y[4] ?? "";
  if (!p || !q) return p === q ? 0 : p ? -1 : 1;
  const left = p.split("."), right = q.split(".");
  for (let i = 0; i < left.length && i < right.length; i++) {
    const ln = /^\d+$/.test(left[i]), rn = /^\d+$/.test(right[i]);
    const c = ln && rn ? compareNumeric(left[i], right[i]) : ln ? -1 : rn ? 1 : left[i] < right[i] ? -1 : left[i] > right[i] ? 1 : 0;
    if (c) return c;
  }
  return left.length === right.length ? 0 : left.length < right.length ? -1 : 1;
}

// A development build is never ordered against a release.
export function newerRelease(target: string, current: string) {
  if (buildKind(current) === "development") return false;
  return (compareVersions(target, current) ?? 0) > 0;
}

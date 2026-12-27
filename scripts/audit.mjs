// Lists the known high and critical vulnerabilities of the npm dependencies that ship (`make audit`), one line each.
// A scheduled check runs it (docs/GUIDE.md) and tells failures apart by the last lines of the output, so the order is
// fixed and nothing that varies from run to run is printed.
// Exit codes: 0 nothing found, 1 vulnerabilities found, 2 the registry could not be asked.
import { spawnSync } from "node:child_process";
import { setTimeout as sleep } from "node:timers/promises";

const projects = ["web/ui", "app"];
const severities = ["critical", "high"];
const tries = 3;

/** The advisories of one project, or undefined when the registry gave no usable answer. */
async function audit(dir) {
  for (let i = 1; i <= tries; i++) {
    const r = spawnSync("pnpm", ["audit", "--prod", "--json"], { cwd: dir, encoding: "utf8", maxBuffer: 64 << 20 });
    try {
      const { advisories } = JSON.parse(r.stdout);
      if (advisories) return Object.values(advisories);
    } catch {
      // Not JSON: pnpm reports a failed request as text.
    }
    if (i === tries) console.error(`${dir}: pnpm audit gave no result\n${r.error ?? r.stderr ?? ""}`);
    else await sleep(5000);
  }
  return undefined;
}

let failed = false;
const lines = [];
for (const dir of projects) {
  const advisories = await audit(dir);
  if (!advisories) {
    failed = true;
    continue;
  }
  for (const a of advisories.filter((a) => severities.includes(a.severity))) {
    const versions = [...new Set(a.findings.map((f) => f.version))].sort().join(", ");
    lines.push(`${dir}: ${a.severity} ${a.module_name} ${versions}, fixed in ${a.patched_versions}, ${a.github_advisory_id}`);
  }
}
for (const line of lines.sort()) console.log(line);
if (failed) process.exit(2);
if (lines.length > 0) process.exit(1);
console.log("audit: ok");

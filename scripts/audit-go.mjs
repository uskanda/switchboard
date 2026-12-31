// Lists the known vulnerabilities whose code the Go programs that ship can reach (`make audit-go`), one line each.
// The Go vulnerability database gives no severity, so a finding counts when govulncheck finds a call to it. The standard
// library counts too, at the version of the `toolchain` line in go.mod, which is what the release build uses.
// A scheduled check runs it (docs/GUIDE.md) and tells failures apart by the last lines of the output, so the order is
// fixed and nothing that varies from run to run is printed.
// Exit codes: 0 nothing found, 1 vulnerabilities found, 2 the check could not be done.
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { setTimeout as sleep } from "node:timers/promises";

const modules = [
  { dir: ".", packages: "./cmd/..." },
  { dir: "web", packages: "./cmd/..." },
];
const tries = 3;

/** The findings of one module by vulnerability and module, or undefined when govulncheck did not finish. */
async function audit({ dir, packages }) {
  const toolchain = /^toolchain (\S+)$/m.exec(readFileSync(`${dir}/go.mod`, "utf8"))?.[1];
  if (!toolchain) {
    console.error(`${dir}/go.mod has no toolchain line`);
    return undefined;
  }
  for (let i = 1; i <= tries; i++) {
    const r = spawnSync("govulncheck", ["-format", "json", packages], {
      cwd: dir,
      encoding: "utf8",
      env: { ...process.env, GOVERSION: toolchain },
      maxBuffer: 256 << 20,
    });
    if (r.error?.code === "ENOENT") {
      console.error("govulncheck is not installed (https://go.dev/doc/security/vuln)");
      return undefined;
    }
    // With JSON output, the exit code is 0 whatever was found.
    if (r.status === 0) return reached(r.stdout);
    if (i === tries) console.error(`${dir}: govulncheck gave no result\n${r.error ?? r.stderr}`);
    else await sleep(5000);
  }
  return undefined;
}

/** govulncheck writes one indented JSON object after another. */
function reached(stdout) {
  const messages = stdout.trim().split(/\n(?=\{)/).map((m) => JSON.parse(m));
  const summaries = new Map(messages.filter((m) => m.osv).map((m) => [m.osv.id, m.osv.summary]));
  const found = new Map();
  for (const { finding } of messages) {
    const at = finding?.trace[0];
    if (!at?.function) continue; // Only required or imported, not called.
    const fix = finding.fixed_version ? `fixed in ${finding.fixed_version}` : "no fix yet";
    const line = `${finding.osv} ${at.module} ${at.version}, ${fix}: ${summaries.get(finding.osv) ?? ""}`;
    found.set(`${finding.osv} ${at.module}`, line);
  }
  return [...found.values()];
}

let failed = false;
const lines = [];
for (const m of modules) {
  const found = await audit(m);
  if (found) lines.push(...found.map((line) => `${m.dir}: ${line}`));
  else failed = true;
}
for (const line of lines.sort()) console.log(line);
if (failed) process.exit(2);
if (lines.length > 0) process.exit(1);
console.log("audit-go: ok");

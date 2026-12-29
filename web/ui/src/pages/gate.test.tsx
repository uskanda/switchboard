import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppRoutes } from "@/App";
import { gateReason } from "@/lib/api";
import { setLanguageChoice } from "@/lib/i18n";
import { dismiss } from "@/lib/toast";

type Answer = { status: number; body?: unknown };

/** answer makes fetch reply by "METHOD path". */
function answer(routes: Record<string, Answer>) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      const key = `${init?.method ?? "GET"} ${input}`;
      const a = routes[key];
      if (!a && key === "GET /api/inbox") return new Response(JSON.stringify({ items: [], errors: [], fetched_at: "" }), { status: 200 });
      if (!a) return new Response(JSON.stringify({ code: "not_found", message: key }), { status: 404 });
      return new Response(a.status === 204 ? null : JSON.stringify(a.body), { status: a.status });
    }),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

function at(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <AppRoutes />
    </MemoryRouter>,
  );
}

type Gate = { level: string; verdict: string; reason?: string; detail?: string; at: string };

const done = {
  project: "o/r", url: "https://github.test/o/r/issues/12", waiting_since: null, question: "?", reason: "",
  n: 1, state: "done", ref: "gh:o/r#12", number: 12, title: "Finished", host: "desk",
  done_since: new Date(Date.now() - 2 * 3600_000).toISOString(), change_url: "https://github.test/o/r/pull/48", change_number: 48, change_sha: "abc",
};
const detail = {
  ref: "gh:o/r#12", title: "Finished", url: "https://github.test/o/r/issues/12", waiting: false, done: true, host: "desk",
  state: "done", reason: "?", since: done.done_since, post: "### The work is done",
  change_url: "https://github.test/o/r/pull/48", change_number: 48, change_sha: "abc",
};
const detailPath = "GET /api/issue?ref=gh%3Ao%2Fr%2312";
const page = "/issue/gh%3Ao%2Fr%2312";

/** serve answers the listing and the issue's own read with gate on both, or on neither. */
function serve(gate?: Gate) {
  answer({
    "GET /api/inbox": { status: 200, body: { items: [{ ...done, gate }], errors: [], fetched_at: "", gate_state: gate && { running: true } } },
    [detailPath]: { status: 200, body: { ...detail, gate } },
  });
}

describe("the merge gate on the page of one issue", () => {
  it("shows the level and the reason the gate does not merge, and keeps the merge button", async () => {
    serve({ level: "auto", verdict: "hold", reason: "human_paths", at: new Date().toISOString() });
    at(page);
    const note = await screen.findByRole("note", { name: "マージの関門" });
    expect(note).toHaveTextContent("条件つき（auto）");
    expect(note).toHaveTextContent("マージしません");
    expect(note).toHaveTextContent("人に回すパス（human_paths）に触れています。");
    expect(screen.getAllByRole("button", { name: "PR #48をマージ" }).length).toBeGreaterThan(0);
  });

  it("says that the gate only records when every condition is met", async () => {
    serve({ level: "always", verdict: "hold", reason: "observe", at: new Date().toISOString() });
    at(page);
    const note = await screen.findByRole("note", { name: "マージの関門" });
    expect(note).toHaveTextContent("任せる（always）");
    expect(note).toHaveTextContent("条件はそろっていますが、記録だけにしています。");
  });

  it("says that the gate merged when its verdict is a merge", async () => {
    serve({ level: "always", verdict: "merge", at: new Date().toISOString() });
    at(page);
    const note = await screen.findByRole("note", { name: "マージの関門" });
    expect(note).toHaveTextContent("関門がマージしました。");
    expect(note).not.toHaveTextContent("マージしません");
  });

  it("shows what the forge said when it refused the merge, as the forge's words", async () => {
    serve({ level: "always", verdict: "hold", reason: "refused", detail: "At least 1 approving review is required.", at: new Date().toISOString() });
    at(page);
    const note = await screen.findByRole("note", { name: "マージの関門" });
    expect(note).toHaveTextContent("フォージがマージを断りました。");
    expect(note).toHaveTextContent("フォージの答え：At least 1 approving review is required.");
  });

  it("shows nothing of the gate on an issue without one", async () => {
    serve();
    at(page);
    expect((await screen.findAllByRole("button", { name: "PR #48をマージ" })).length).toBeGreaterThan(0);
    expect(screen.queryByRole("note", { name: "マージの関門" })).toBeNull();
  });

  it("shows a reason it does not know as it came", async () => {
    serve({ level: "auto", verdict: "hold", reason: "a_later_reason", at: new Date().toISOString() });
    at(page);
    expect(await screen.findByRole("note", { name: "マージの関門" })).toHaveTextContent("a_later_reason");
  });

  it("is in English when the language is English", async () => {
    setLanguageChoice("en");
    serve({ level: "auto", verdict: "hold", reason: "ci_pending", at: new Date().toISOString() });
    at(page);
    const note = await screen.findByRole("note", { name: "Merge gate" });
    expect(note).toHaveTextContent("Conditional (auto)");
    expect(note).toHaveTextContent("Not merging");
    expect(note).toHaveTextContent("The CI has not finished.");
    expect(screen.getAllByRole("button", { name: "Merge PR #48" }).length).toBeGreaterThan(0);
  });
});

const result = { ref: "gh:o/r#12", number: 48, sha: "abc1234def", level: "auto", at: "2026-11-01T09:00:00Z" };
const lowered = { ref: "gh:o/r", configured: "always", level: "auto", cause: "base_ci", issue: "gh:o/r#12", number: 48, at: "2026-11-01T09:00:00Z" };

/** listing answers the listing with the state of the gate and what it merged, and the settings' own reads. */
function listing(
  gate_state: { running: boolean; stopped?: string; demoted?: (typeof lowered)[] } | undefined,
  more: Record<string, Answer> = {},
  gate_results: (typeof result)[] = [],
) {
  answer({
    "GET /api/inbox": { status: 200, body: { items: [], errors: [], fetched_at: "", gate_state, gate_results } },
    "GET /api/instructions": { status: 200, body: { host: "desk", items: [] } },
    "GET /api/projects": { status: 200, body: { host: "desk", enabled: false, items: [] } },
    ...more,
  });
}

describe("what the merge gate merged", () => {
  const listings = () => vi.mocked(fetch).mock.calls.filter(([input]) => input === "/api/inbox").length;

  it("is told once, with the change request, the issue, the level and the commit", async () => {
    listing({ running: true }, {}, [result]);
    const first = at("/");
    const told = await screen.findByText("関門がPR #48をマージしました");
    expect(told.closest("li")).toHaveTextContent("o/r#12 GitHub、段階 auto、コミット abc1234");
    first.unmount();
    dismiss();
    // The next visit reads a listing that names the same merge: it is not told again.
    const before = listings();
    at("/");
    await waitFor(() => expect(listings()).toBeGreaterThan(before));
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByText("関門がPR #48をマージしました")).toBeNull();
  });

  it("tells a merge request as GitLab names it", async () => {
    listing({ running: true }, {}, [{ ...result, ref: "gl:nas/tools/sb#7", number: 9 }]);
    at("/");
    const told = await screen.findByText("関門がMR !9をマージしました");
    expect(told.closest("li")).toHaveTextContent("nas/tools/sb#7 GitLab");
  });

  it("is told in English when the language is English", async () => {
    setLanguageChoice("en");
    listing({ running: true }, {}, [result]);
    at("/");
    const told = await screen.findByText("The merge gate merged PR #48");
    expect(told.closest("li")).toHaveTextContent("o/r#12 GitHub. Level auto, commit abc1234");
  });
});

describe("the merge gate on the settings page", () => {
  it("stops the gate after asking, and says how it is resumed", async () => {
    listing({ running: true }, { "POST /api/gate/stop": { status: 204 } });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    expect(section).toHaveTextContent("関門は動いています。");
    await userEvent.click(within(section).getByRole("button", { name: "関門を止める" }));
    const dialog = await screen.findByRole("dialog", { name: "関門を止めますか？" });
    expect(dialog).toHaveTextContent("switchboard inbox gate resume");
    // Nothing is sent before the person confirms.
    expect(vi.mocked(fetch).mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === "POST")).toBe(false);
    await userEvent.click(within(dialog).getByRole("button", { name: "止める" }));
    await screen.findByText("関門を止めました");
    const post = vi.mocked(fetch).mock.calls.find(([input]) => input === "/api/gate/stop");
    expect(post?.[1]).toMatchObject({ method: "POST", headers: { "Content-Type": "application/json" } });
    // The section says at once that the gate is stopped and how it is resumed, and has no way to resume it.
    await waitFor(() => expect(section).toHaveTextContent("関門は止まっています。"));
    expect(section).toHaveTextContent("switchboard inbox gate resume");
    expect(within(section).queryByRole("button")).toBeNull();
  });

  it("backs out of the stop without sending anything", async () => {
    listing({ running: true });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    await userEvent.click(within(section).getByRole("button", { name: "関門を止める" }));
    const dialog = await screen.findByRole("dialog", { name: "関門を止めますか？" });
    await userEvent.click(within(dialog).getByRole("button", { name: "やめる" }));
    expect(vi.mocked(fetch).mock.calls.some(([input]) => input === "/api/gate/stop")).toBe(false);
    expect(section).toHaveTextContent("関門は動いています。");
  });

  it("shows a stopped gate with the command that resumes it, and no way to resume it on the page", async () => {
    listing({ running: false, stopped: "manual" });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    expect(section).toHaveTextContent("関門は止まっています。");
    expect(section).toHaveTextContent("switchboard inbox gate resume");
    expect(within(section).queryByRole("button")).toBeNull();
  });

  it.each([
    ["config", "設定（inbox.merge_gate.enabled）で止めてあります。"],
    ["shared_inbox", "グループと共有する受信箱では、関門はマージしません。"],
    ["state", "関門の状態を読み書きできないため、止まっています。"],
  ])("says why the gate is off for %s", async (stopped, text) => {
    listing({ running: false, stopped });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    expect(section).toHaveTextContent(text);
    expect(within(section).queryByRole("button")).toBeNull();
  });

  it("is not shown when no project is one the gate covers", async () => {
    listing(undefined);
    at("/settings");
    await screen.findByRole("heading", { level: 1, name: "設定" });
    await screen.findByRole("heading", { level: 2, name: "表示" });
    expect(screen.queryByRole("region", { name: "マージの関門" })).toBeNull();
  });

  it("is in English when the language is English", async () => {
    setLanguageChoice("en");
    listing({ running: true }, { "POST /api/gate/stop": { status: 204 } });
    at("/settings");
    const section = await screen.findByRole("region", { name: "Merge gate" });
    expect(section).toHaveTextContent("The gate is running.");
    await userEvent.click(within(section).getByRole("button", { name: "Stop the gate" }));
    const dialog = await screen.findByRole("dialog", { name: "Stop the gate?" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Stop" }));
    await screen.findByText("The gate is stopped");
  });

  it("shows a project whose level was lowered, with the command that puts it back and no way to do so on the page", async () => {
    listing({ running: false, stopped: "manual", demoted: [lowered] });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    const item = within(within(section).getByRole("list", { name: "段階の下がったプロジェクト" })).getByRole("listitem");
    expect(item).toHaveTextContent("gh:o/r");
    expect(item).toHaveTextContent("設定は always、今は auto です。");
    expect(item).toHaveTextContent("関門がマージした #48 の後で、統合先のCIが失敗しました。");
    expect(item).toHaveTextContent("switchboard inbox gate restore gh:o/r");
    expect(item).toHaveTextContent("この画面からは戻せません。");
    expect(within(section).queryByRole("button")).toBeNull();
  });

  it("keeps the stop as the only button while a level is lowered and the gate runs", async () => {
    listing({ running: true, demoted: [lowered] });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    await within(section).findByRole("list", { name: "段階の下がったプロジェクト" });
    expect(within(section).getAllByRole("button").map((b) => b.textContent)).toEqual(["関門を止める"]);
  });

  it("names a revert, a merge request, and a project the gate no longer merges in", async () => {
    listing({
      running: true,
      demoted: [lowered, { ref: "gl:nas/x", configured: "auto", level: "never", cause: "revert", issue: "gl:nas/x#3", number: 7, at: "2026-11-02T09:00:00Z" }],
    });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    const items = within(await within(section).findByRole("list", { name: "段階の下がったプロジェクト" })).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[1]).toHaveTextContent("gl:nas/x");
    expect(items[1]).toHaveTextContent("設定は auto、今は never です。");
    expect(items[1]).toHaveTextContent("関門は、このプロジェクトでマージしません。");
    expect(items[1]).toHaveTextContent("関門がマージした !7 が、取り消されました。");
    expect(items[1]).toHaveTextContent("switchboard inbox gate restore gl:nas/x");
    expect(items[0]).not.toHaveTextContent("関門は、このプロジェクトでマージしません。");
  });

  it("shows no list of lowered levels when none is lowered", async () => {
    listing({ running: true });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    expect(within(section).queryByRole("list", { name: "段階の下がったプロジェクト" })).toBeNull();
  });

  it("shows a lowered level in English when the language is English", async () => {
    setLanguageChoice("en");
    listing({ running: true, demoted: [lowered, { ...lowered, ref: "gh:o/s", cause: "revert", level: "never", configured: "auto" }] });
    at("/settings");
    const section = await screen.findByRole("region", { name: "Merge gate" });
    const items = within(await within(section).findByRole("list", { name: "Projects with a lowered level" })).getAllByRole("listitem");
    expect(items[0]).toHaveTextContent("Set to always, now auto.");
    expect(items[0]).toHaveTextContent("The CI of the base branch failed after the gate merged #48.");
    expect(items[0]).toHaveTextContent("switchboard inbox gate restore gh:o/r");
    expect(items[0]).toHaveTextContent("This page cannot put it back.");
    expect(items[1]).toHaveTextContent("Set to auto, now never.");
    expect(items[1]).toHaveTextContent("The gate does not merge in this project.");
    expect(items[1]).toHaveTextContent("#48, which the gate merged, was reverted.");
  });

  it("says so when the stop fails", async () => {
    listing({ running: true }, { "POST /api/gate/stop": { status: 500, body: { code: "invalid", message: "the stop could not be kept in the state directory" } } });
    at("/settings");
    const section = await screen.findByRole("region", { name: "マージの関門" });
    await userEvent.click(within(section).getByRole("button", { name: "関門を止める" }));
    const dialog = await screen.findByRole("dialog", { name: "関門を止めますか？" });
    await userEvent.click(within(dialog).getByRole("button", { name: "止める" }));
    await screen.findByText("関門を止められませんでした");
    expect(section).toHaveTextContent("関門は動いています。");
    expect(within(section).getByRole("button", { name: "関門を止める" })).toBeEnabled();
  });
});

describe("gateReason", () => {
  // The reasons the inbox service gives (internal/gate and inboxserve.NotJudged): each has a sentence in both languages.
  const reasons = [
    "stopped", "shared_inbox", "observe", "daily_limit", "base_pending", "no_change_request", "edited", "instruction", "pushed",
    "not_open", "wrong_base", "conflict", "computing", "unreadable", "ci_pending", "ci_failed", "no_ci", "base_red",
    "review_pending", "review_error", "blocking", "floor", "unattended", "rules_invalid", "human_paths", "too_large",
    "critical", "not_single", "refused", "forbidden", "not_judged",
  ];
  it.each(reasons)("has a sentence for %s in both languages", (reason) => {
    for (const lang of ["ja", "en"] as const) {
      const text = gateReason(lang, reason);
      expect(text).not.toBe(reason);
      expect(text.length).toBeGreaterThan(5);
    }
  });
});

import { payloadOf, routeOf } from "./payload";

const plan = { ref: "gh:o/r#20", state: "waiting", reason: "plan", since: "2026-11-02T09:30:00Z" };

describe("payloadOf", () => {
  it("reads the payload as content.data carries it", () => {
    expect(payloadOf(plan)).toEqual(plan);
  });

  it("reads it from a JSON string, as a background task gets it", () => {
    expect(payloadOf({ body: JSON.stringify(plan) })).toEqual(plan);
    expect(payloadOf({ dataString: JSON.stringify(plan) })).toEqual(plan);
  });

  it("is null for anything else", () => {
    expect(payloadOf(undefined)).toBeNull();
    expect(payloadOf({ body: "not json" })).toBeNull();
    expect(payloadOf({ ref: 12 })).toBeNull();
  });
});

describe("routeOf", () => {
  it("opens the issue's page on the notification itself", () => {
    expect(routeOf("expo.modules.notifications.actions.DEFAULT", plan)).toEqual({ kind: "open", path: "/issue/gh%3Ao%2Fr%2320" });
  });

  it("opens the merge dialog on merge", () => {
    const done = { ref: "gh:o/r#12", state: "done", since: "2026-11-02T09:30:00Z", change_number: 9, change_sha: "abc" };
    expect(routeOf("merge", done)).toEqual({ kind: "open", path: "/issue/gh%3Ao%2Fr%2312?action=merge" });
  });

  // A merge the gate made (ADR-089): the body the inbox service sends, with the level of the project's merge.
  const merged = { ref: "gh:o/r#12", state: "merged", since: "2026-11-02T09:30:00Z", change_number: 9, change_sha: "abc", level: "auto" };

  it("reads the notification of a merge the gate made", () => {
    expect(payloadOf({ body: JSON.stringify(merged) })).toEqual(merged);
  });

  it("opens the issue on a merge the gate made, and never the merge dialog", () => {
    expect(routeOf("expo.modules.notifications.actions.DEFAULT", merged)).toEqual({ kind: "open", path: "/issue/gh%3Ao%2Fr%2312" });
    expect(routeOf("merge", merged)).toEqual({ kind: "open", path: "/issue/gh%3Ao%2Fr%2312" });
    expect(routeOf("approve", merged)).toEqual({ kind: "open", path: "/issue/gh%3Ao%2Fr%2312" });
  });

  // A level the gate lowered (ADR-089): ref is the issue whose merge was the cause, project the one that was lowered.
  const demoted = {
    ref: "gh:o/r#12", state: "demoted", since: "2026-11-02T09:30:00Z", project: "gh:o/r", from: "always", level: "auto", cause: "base_ci",
    change_number: 9,
  };

  it("reads the notification of a level the gate lowered", () => {
    expect(payloadOf({ body: JSON.stringify(demoted) })).toEqual(demoted);
  });

  it("opens the settings on a level the gate lowered, whatever was pressed", () => {
    expect(routeOf("expo.modules.notifications.actions.DEFAULT", demoted)).toEqual({ kind: "open", path: "/settings" });
    expect(routeOf("merge", demoted)).toEqual({ kind: "open", path: "/settings" });
    expect(routeOf("approve", demoted)).toEqual({ kind: "open", path: "/settings" });
  });

  it("opens the plan instead of approving it while the WUI asks for a login", () => {
    expect(routeOf("approve", plan, true)).toEqual({ kind: "open", path: "/issue/gh%3Ao%2Fr%2320" });
  });

  it("approves only a plan, with the start of its wait", () => {
    expect(routeOf("approve", plan)).toEqual({ kind: "approve", ref: "gh:o/r#20", since: "2026-11-02T09:30:00Z" });
    expect(routeOf("approve", { ...plan, reason: "question" })).toEqual({ kind: "open", path: "/issue/gh%3Ao%2Fr%2320" });
  });
});

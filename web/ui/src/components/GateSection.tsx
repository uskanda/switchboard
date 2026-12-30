import { useId, useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Spinner } from "@/components/ui/spinner";
import { ApiError, stopGate, type GateDemotion, type Inbox } from "@/lib/api";
import { dateTimeText } from "@/lib/freshness";
import { defineMessages, errorText, useLang, useMessages } from "@/lib/i18n";
import { common } from "@/lib/i18n/common";
import { useInbox } from "@/lib/inbox";
import { toast } from "@/lib/toast";

/** messages is the text of the merge gate's section of the settings: its state, the stop and its dialog, and the lowered levels. */
const messages = defineMessages({
  ja: {
    heading: "マージの関門",
    running: "関門は動いています。",
    runningNote: "条件のそろったPR/MRを、プロジェクトの設定に従って関門がマージします。人のマージは今までどおりできます。",
    /** why says why the gate is off or stopped, by the reason the listing gives. */
    why: {
      config: "設定（inbox.merge_gate.enabled）で止めてあります。",
      shared_inbox: "グループと共有する受信箱では、関門はマージしません。",
      manual: "関門は止まっています。",
      state: "関門の状態を読み書きできないため、止まっています。",
    } as Record<string, string>,
    stopped: "関門は止まっています。",
    resume: (command: ReactNode) => <>再開は、受信箱のサービスの端末で {command} を実行します。この画面からは再開できません。</>,
    repair: (command: ReactNode) => (
      <>理由は、受信箱のサービスのログに出ています。状態のファイルの場所は、受信箱のサービスの端末の {command} が示します。</>
    ),
    stop: "関門を止める",
    ask: "関門を止めますか？",
    explained: (command: ReactNode) => (
      <>
        止めると、関門は、どのプロジェクトでもマージと判定をしなくなります。人のマージは今までどおりできます。再開は、受信箱のサービスの端末で{" "}
        {command} を実行します。この画面からは再開できません。
      </>
    ),
    keep: "やめる",
    confirm: "止める",
    stopping: "止めています",
    done: "関門を止めました",
    failed: "関門を止められませんでした",
    unreachable: common.ja.unreachable,
    lowered: "段階の下がったプロジェクト",
    levels: (configured: string, level: string) => `設定は ${configured}、今は ${level} です。`,
    never: "関門は、このプロジェクトでマージしません。",
    /** cause says why the gate lowered a level, by the cause the listing gives; change is "#9" or "!9". */
    cause: {
      base_ci: (change: string) => `関門がマージした ${change} の後で、統合先のCIが失敗しました。`,
      revert: (change: string) => `関門がマージした ${change} が、取り消されました。`,
    } as Record<string, (change: string) => string>,
    restore: (command: ReactNode) => <>設定の段階へ戻すには、受信箱のサービスの端末で {command} を実行します。この画面からは戻せません。</>,
  },
  en: {
    heading: "Merge gate",
    running: "The gate is running.",
    runningNote:
      "The gate merges the pull and merge requests that meet every condition, as each project is set. You can still merge by hand.",
    why: {
      config: "It is turned off in the config (inbox.merge_gate.enabled).",
      shared_inbox: "The gate does not merge in an inbox shared with groups.",
      manual: "The gate is stopped.",
      state: "It is stopped because the inbox service cannot read or write what it keeps of the gate.",
    },
    stopped: "The gate is stopped.",
    resume: (command) => <>To resume it, run {command} on the host of the inbox service. This page cannot resume it.</>,
    repair: (command) => <>The inbox service's log says why. {command} on its host names the state file.</>,
    stop: "Stop the gate",
    ask: "Stop the gate?",
    explained: (command) => (
      <>
        Once stopped, the gate merges and judges nothing, in any project. You can still merge by hand. To resume it, run {command} on
        the host of the inbox service. This page cannot resume it.
      </>
    ),
    keep: "Keep it running",
    confirm: "Stop",
    stopping: "Stopping",
    done: "The gate is stopped",
    failed: "The gate could not be stopped",
    unreachable: common.en.unreachable,
    lowered: "Projects with a lowered level",
    levels: (configured, level) => `Set to ${configured}, now ${level}.`,
    never: "The gate does not merge in this project.",
    cause: {
      base_ci: (change) => `The CI of the base branch failed after the gate merged ${change}.`,
      revert: (change) => `${change}, which the gate merged, was reverted.`,
    },
    restore: (command) => (
      <>To put it back to the level it is set to, run {command} on the host of the inbox service. This page cannot put it back.</>
    ),
  },
});

const code = (text: string) => <code className="font-mono text-mono-sm">{text}</code>;

/** Lowered is one project whose level the gate lowered: the levels, the cause, when, and the command that puts it back. */
function Lowered({ d }: { d: GateDemotion }) {
  const t = useMessages(messages);
  const lang = useLang();
  const change = `${d.ref.startsWith("gl:") ? "!" : "#"}${d.number}`;
  const at = new Date(d.at);
  return (
    <li className="flex flex-col gap-xs">
      <p className="break-words font-medium">{d.ref}</p>
      <p className="break-words">
        {t.levels(d.configured, d.level)}
        {d.level === "never" && ` ${t.never}`}
      </p>
      <p className="break-words text-label-md text-muted">
        {t.cause[d.cause]?.(change) ?? d.cause}
        {!Number.isNaN(at.getTime()) && (
          <>
            {" "}
            <time dateTime={d.at}>{dateTimeText(lang, at)}</time>
          </>
        )}
      </p>
      <p className="break-words text-label-md text-muted">{t.restore(code(`switchboard inbox gate restore ${d.ref}`))}</p>
    </li>
  );
}

/**
 * GateSection is the merge gate in the settings (ADR-089): whether it runs, and why not. While it runs, a button stops
 * it after asking in a dialog; the focus starts on backing out. A stopped gate names the command that resumes it on
 * the host of the inbox service: this page stops the gate and does nothing else to it. The section is drawn only when
 * the listing has the state of a gate, which is when a project is one the gate covers.
 *
 * The projects whose level the gate lowered are listed whether it runs or not, each with the command that puts the
 * level back on the host: the page has no way to do so.
 *
 * A stop that worked shows as stopped at once, until the next listing says what the inbox service has.
 */
export function GateSection() {
  const t = useMessages(messages);
  const { inbox } = useInbox();
  const dialog = useRef<HTMLDialogElement>(null);
  const backOut = useRef<HTMLButtonElement>(null);
  const id = useId();
  const [sending, setSending] = useState(false);
  // stoppedOn is the listing shown when this page stopped the gate: that listing still says the gate runs.
  const [stoppedOn, setStoppedOn] = useState<Inbox | null>(null);
  const state = inbox?.gate_state;
  if (!inbox || !state) return null;
  const why = stoppedOn === inbox ? "manual" : state.running ? "" : (state.stopped ?? "");

  async function confirm() {
    setSending(true);
    try {
      await stopGate();
      setStoppedOn(inbox);
      toast.success(t.done);
    } catch (err) {
      if (err instanceof ApiError && err.code === "unavailable") toast.error(t.unreachable);
      else toast.error(t.failed, { description: errorText(err) });
    } finally {
      setSending(false);
      dialog.current?.close();
    }
  }

  function ask() {
    dialog.current?.showModal();
    backOut.current?.focus();
  }

  const running = state.running && why === "";
  const demoted = state.demoted ?? [];
  return (
    <section aria-labelledby="gate-heading" data-gate-state={running ? "running" : why || "stopped"} className="flex flex-col gap-sm">
      <h2 id="gate-heading" className="text-body-md font-semibold">
        {t.heading}
      </h2>
      <Card>
        {running ? (
          <div className="flex flex-col gap-sm">
            <p className="font-medium">{t.running}</p>
            <p className="text-label-md text-muted">{t.runningNote}</p>
            <div className="flex justify-end">
              <Button type="button" variant="secondary" onClick={ask} disabled={sending}>
                {sending && <Spinner />}
                {t.stop}
              </Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-col gap-sm">
            <p className="font-medium">{t.why[why] ?? t.stopped}</p>
            {why === "manual" && <p className="text-label-md text-muted">{t.resume(code("switchboard inbox gate resume"))}</p>}
            {why === "state" && <p className="text-label-md text-muted">{t.repair(code("switchboard inbox gate status"))}</p>}
          </div>
        )}
      </Card>
      {demoted.length > 0 && (
        <Card className="flex flex-col gap-sm">
          <h3 id={`${id}-lowered`} className="font-medium">
            {t.lowered}
          </h3>
          <ul aria-labelledby={`${id}-lowered`} className="flex flex-col gap-md">
            {demoted.map((d) => (
              <Lowered key={d.ref} d={d} />
            ))}
          </ul>
        </Card>
      )}
      {running && (
        <Dialog ref={dialog} aria-labelledby={`${id}-heading`} onCancel={(e) => sending && e.preventDefault()}>
          <div className="flex flex-col gap-md">
            <h2 id={`${id}-heading`} className="text-headline-md font-semibold">
              {t.ask}
            </h2>
            <p className="break-words">{t.explained(code("switchboard inbox gate resume"))}</p>
            <div className="flex flex-wrap justify-end gap-sm">
              <Button ref={backOut} type="button" variant="secondary" onClick={() => dialog.current?.close()} disabled={sending}>
                {t.keep}
              </Button>
              <Button type="button" onClick={() => void confirm()} disabled={sending}>
                {sending && <Spinner />}
                {sending ? t.stopping : t.confirm}
              </Button>
            </div>
          </div>
        </Dialog>
      )}
    </section>
  );
}

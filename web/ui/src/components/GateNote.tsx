import { type Gate, gateReason } from "@/lib/api";
import { defineMessages, useLang, useMessages } from "@/lib/i18n";

/** messages is the text of the merge gate's note on the page of one issue. */
const messages = defineMessages({
  ja: {
    label: "マージの関門",
    /** level names the project's merge, with the word of the configuration after it. */
    level: { always: "任せる（always）", auto: "条件つき（auto）" } as Record<string, string>,
    hold: "マージしません",
    merge: "条件がそろいました。マージします。",
    sep: "：",
  },
  en: {
    label: "Merge gate",
    level: { always: "Entrusted (always)", auto: "Conditional (auto)" },
    hold: "Not merging",
    merge: "Every condition is met. Merging.",
    sep: ": ",
  },
});

/**
 * GateNote says what the merge gate decided on the change request of a done issue (ADR-089): the level of the
 * project's merge, and why the gate does not merge, in a sentence. It takes nothing away: a person may merge whatever
 * the gate says.
 */
export function GateNote({ gate }: { gate: Gate }) {
  const t = useMessages(messages);
  const lang = useLang();
  const level = t.level[gate.level] ?? gate.level;
  return (
    <p role="note" aria-label={t.label} data-gate={gate.verdict} className="text-label-md text-muted">
      <span className="font-medium">
        {t.label}
        {t.sep}
        {level}
      </span>{" "}
      {gate.verdict === "merge" ? (
        t.merge
      ) : (
        <>
          {t.hold}
          {t.sep}
          {gateReason(lang, gate.reason)}
        </>
      )}
    </p>
  );
}

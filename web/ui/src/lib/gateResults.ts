import { useEffect, useRef } from "react";
import { changeName, type Inbox } from "@/lib/api";
import { currentLang, defineMessages } from "@/lib/i18n";
import { refText } from "@/lib/ref";
import { toast } from "@/lib/toast";

/** messages is the text of the toast that tells a merge the gate made. */
const messages = defineMessages({
  ja: {
    merged: (name: string) => `関門が${name}をマージしました`,
    about: (issue: string, level: string, sha: string) => `${issue}、段階 ${level}、コミット ${sha}`,
  },
  en: {
    merged: (name) => `The merge gate merged ${name}`,
    about: (issue, level, sha) => `${issue}. Level ${level}, commit ${sha}`,
  },
});

/** storageKey is where the merges of the gate already told are remembered, as "ref@at". */
const storageKey = "switchboard.gateMergeTold";

function loadTold(): Set<string> {
  try {
    const v: unknown = JSON.parse(window.localStorage.getItem(storageKey) ?? "[]");
    return new Set(Array.isArray(v) ? v.filter((k): k is string => typeof k === "string") : []);
  } catch {
    return new Set();
  }
}

function saveTold(told: Set<string>) {
  try {
    window.localStorage.setItem(storageKey, JSON.stringify([...told]));
  } catch {
    // A browser without storage tells a merge again on the next visit; nothing else is lost.
  }
}

/**
 * useGateResults tells, once each, the change requests the merge gate merged (the listing's gate_results, ADR-089):
 * the change request, then the issue, the level of the project's merge and the commit. What was told is remembered in
 * localStorage, as the results of the automatic merges are (lib/autoMergeResults.ts): a page opened the next morning
 * tells what the gate merged overnight, and only that; a merge another tab told is not told again here, and keys the
 * listing no longer names are forgotten.
 */
export function useGateResults(inbox: Inbox | null) {
  const told = useRef<Set<string>>(new Set());
  useEffect(() => {
    if (!inbox) return;
    // The toasts are told from this effect, outside the drawing, in the language shown when the listing came.
    const t = messages[currentLang()];
    told.current = new Set([...told.current, ...loadTold()]);
    const listed = new Set<string>();
    for (const r of inbox.gate_results ?? []) {
      const key = `${r.ref}@${r.at}`;
      listed.add(key);
      if (told.current.has(key)) continue;
      told.current.add(key);
      toast.success(t.merged(changeName(r.ref, r.number)), { description: t.about(refText(r.ref), r.level, r.sha.slice(0, 7)) });
    }
    told.current = new Set([...told.current].filter((k) => listed.has(k)));
    saveTold(told.current);
  }, [inbox]);
}

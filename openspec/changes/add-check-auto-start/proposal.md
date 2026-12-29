# Proposal

## Why

定期検査（ADR-085）が失敗すると、エージェントはissueを作って知らせる。直す実行は、人が始めるラベルを付けるまで始まらない。機械が見つけた失敗が、人の1手を待って止まる（2026-12-29の構成レビューのB4）。

## What Changes

- プロジェクトの `checks[]` に `on_failure` を足す。値は `plan` か `ready` で、既定は無し（今までと同じ）である。
- `on_failure` のある検査が失敗すると、エージェントは、その検査のissueに始めるラベルを自分で付ける。`plan` は `agent:plan`、`ready` は `agent:ready` である。付けるのは、issueを作るときと、状態ラベルの無いissueで失敗の内容が変わったときである。
- `checks[]` に `max_starts_per_week`（既定は3）を足す。1つの検査が直近7日間に自分で始めた回数がこの値に達したら、ラベルを付けず、issueに理由を書く。
- エージェントのアカウントが付けた始めるラベルのうち、検査が自分で付けたものを、実行の開始として受け付ける。エージェントのアカウントが信頼済みでなくても始まる。
- 監査ログに `check.auto_started` を足す。

## Capabilities

### New Capabilities

- なし

### Modified Capabilities

- `scheduled-check`: 失敗したときに自分で実行を始める設定と、その回数の上限を足す。
- `config`: `checks[].on_failure` と `checks[].max_starts_per_week` を足す。
- `trust`: 検査が自分で付けた始めるラベルを、実行の開始として受け付ける。

## Impact

- `internal/config/checks.go`、`internal/agent/checks.go`、`internal/agent/agent.go`（`decide`）、`internal/agent/messages.go`。
- 文書：`docs/DECISIONS.md`（ADR-088）、`docs/GUIDE.md`、`docs/GUIDE.ja.md`、`docs/SPEC.md`、`docs/SECURITY.md`、`docs/SECURITY.ja.md`。
- 既定では動きは変わらない。`on_failure` を書いた端末でだけ、人の手なしで `claude` が起動する。

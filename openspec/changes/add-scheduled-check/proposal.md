# Proposal

## Why

依存の脆弱性は、コードを変えなくても増える。CIはpushとPRのときにしか動かないので、しばらく触らないリポジトリでは気づけない。決まった時刻に検査を動かし、失敗を、人とエージェントがいつも見ているissueに届ける。

## What Changes

- プロジェクトの設定に `<projects[].checks>` を足す。検査は、名前、cron式の時刻、コマンドの一覧を持つ
- エージェントが、時刻の来た検査を `base_branch` の先頭で実行する。sandboxの外で、フォージのトークンの無い環境で動かす。実行と同じスロットを使い、issueと直す実行を先にする
- 失敗したら、`agent:check` の付いたissueを検査ごとに1つ作る。失敗の内容が変わったときと成功に戻ったときにコメントし、Telegramに知らせる
- 人が始めるラベルを付けると、直す実行が始まる。検査の書いた文は、データとして渡す
- 公開リポジトリのissueには、失敗したコマンドと終了コードだけを書く
- `switchboard labels sync` が、検査のあるプロジェクトに `agent:check` を作る

## Capabilities

### New Capabilities

- `scheduled-check`: 定期検査の時刻、実行、結果の書き方

### Modified Capabilities

- `config`: `<projects[].checks>` と `<labels.check>` の要件を足す
- `trust`: 検査のissueの見分け方と、検査の文の扱いの要件を足す
- `agent-run`: 検査のissueの実行に渡すプロンプトの要件を足す
- `state-labels`: `agent:check` を作る要件を足す
- `notify`: 検査の通知の要件を足す

## Impact

- 新しい `internal/cron`、`internal/agent/checks.go`、`internal/config/checks.go`、`internal/workspace/check.go`
- `internal/marker`（`check` と `digest`）、`internal/trust`、`internal/prompt`、`internal/labels`、`internal/notify`
- `docs/DECISIONS.md`（ADR-085）、`docs/GUIDE.md`、`docs/SECURITY.md` とその日本語版、ほかの設計の文書
- 新しい依存は無い。`checks` を書かないプロジェクトの動きは変わらない
- 前のバイナリは `checks` と `labels.check` を未知のキーとして拒む。戻すときは設定から消す

# Spec Delta

## ADDED Requirements

### Requirement: 検査の自動の開始の設定
設定は、`projects[].checks[].on_failure` に `plan` か `ready` を書けなければならない（MUST）。書かなければ、検査は実行を始めない。
設定は、`projects[].checks[].max_starts_per_week` に1以上の整数を書けなければならない（MUST）。書かなければ、3とする。
ほかの値は、設定の誤りとして報告しなければならない（MUST）。

#### Scenario: 知らない値
- **WHEN** `on_failure: go` と書かれている
- **THEN** 設定の読み込みは、その項目の名前を挙げて失敗する

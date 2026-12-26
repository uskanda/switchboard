# Spec Delta

## ADDED Requirements

### Requirement: 検査のラベルの作成
`switchboard labels sync` は、`<projects[].checks>` のあるプロジェクトに、状態ラベルに加えて `<labels.check>` のラベルを作らなければならない（MUST）。
`<labels.check>` は状態を表さない。エージェントは、状態の付け替えでこのラベルを外してはならない（MUST NOT）。

#### Scenario: 検査のあるプロジェクトと無いプロジェクト
- **WHEN** 検査のあるプロジェクトAと、検査の無いプロジェクトBに `switchboard labels sync` を実行する
- **THEN** `agent:check` はAにだけ作られる

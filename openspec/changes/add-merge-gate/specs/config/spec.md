# Spec Delta

## ADDED Requirements

### Requirement: マージの段階の設定
設定の `projects` の各項目は、文字列の `merge` を持てなければならない（MUST）。値は `always`、`auto`、`never` のどれかである。
`merge` の無い項目の段階は、`never` でなければならない（MUST）。
`merge` の値がこの3つのどれでもないとき、`switchboard` は、設定の誤りとして、項目の場所を示して報告しなければならない（MUST）。
設定は、全部のプロジェクトの段階をまとめて決めるキーを持ってはならない（MUST NOT）。
`merge` と `merge_observe` の変化は、`projects` の読み直しとともに反映しなければならない（MUST）。

#### Scenario: 書いていない項目
- **WHEN** `merge` の無いプロジェクトの項目を読む
- **THEN** 誤りにならず、そのプロジェクトの段階は `never` になる

#### Scenario: 知らない値
- **WHEN** あるプロジェクトの `merge` に `yes` を書いて、設定を読む
- **THEN** 設定の誤りが報告され、その項目の場所が示される

### Requirement: 記録だけの設定
設定の `projects` の各項目は、真偽値の `merge_observe` を持てなければならない（MUST）。無いときは、`merge` が `always` か `auto` の項目で真とする。関門がマージするのは、`merge_observe: false` を書いた項目だけである。
`merge` が `never` の項目と、`merge` の無い項目では、`merge_observe` は何もしない。

#### Scenario: 記録だけで始める
- **WHEN** あるプロジェクトに `merge: auto` だけを書く
- **THEN** 誤りにならず、そのプロジェクトは記録だけの対象になる

#### Scenario: 関門に任せる
- **WHEN** あるプロジェクトに `merge: auto` と `merge_observe: false` を書く
- **THEN** そのプロジェクトは、関門がマージする対象になる

### Requirement: 関門の設定
設定の `inbox` は、`merge_gate` を持てなければならない（MUST）。`merge_gate` は、真偽値の `enabled` と、整数の `max_per_day` を持つ。
`enabled` の無いときは真とし、`max_per_day` の無いときは10とする。
`max_per_day` が1より小さいとき、`switchboard` は、設定の誤りとして報告しなければならない（MUST）。
`merge_gate` の無い設定は、今までどおり読めなければならない（MUST）。
`<inbox.merge_gate>` の変化は、`projects` 以外の変化として扱い、再起動まで反映しない。すぐに止めるには、関門を止める操作を使う。

#### Scenario: 項目が無い設定
- **WHEN** `inbox` に `merge_gate` の無い設定を読む
- **THEN** 誤りにならず、`enabled` は真、`max_per_day` は10になる

#### Scenario: 上限が0
- **WHEN** `<inbox.merge_gate.max_per_day>` に0を書いて、設定を読む
- **THEN** 設定の誤りが報告される

### Requirement: 判定役の実行のモデルの設定
設定の `agent` は、`<agent.review>` に `model` と `effort` を持てなければならない（MUST）。
`<agent.review>` の無い設定は、今までどおり読めなければならない（MUST）。
`<agent.review>` の変化は、`projects` 以外の変化として扱い、再起動まで反映しない。

#### Scenario: 項目が無い設定
- **WHEN** `agent` に `review` の無い設定を読む
- **THEN** 誤りにならず、判定役の実行のモデルとeffortは空になる

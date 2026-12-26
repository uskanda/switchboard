# Spec Delta

## ADDED Requirements

### Requirement: 定期検査の設定
プロジェクトの設定は、`<projects[].checks>` に検査の一覧を持てなければならない（MUST）。
検査は、`name`、`schedule`、`commands` を持つ。`name` は、英小文字と数字と1つずつのハイフンからなる40文字までの名前で、プロジェクトの中で重ならないものとする。`schedule` は、分・時・日・月・曜日の5項目のcron式とする。`commands` は、空でないコマンドを1つ以上持つ。
これに合わない検査があるとき、エージェントは、その場所を示して設定の誤りとしなければならない（MUST）。

#### Scenario: 誤ったcron式
- **WHEN** `schedule: "0 25 * * *"` の検査がある設定を読む
- **THEN** 誤りになり、`projects[0].checks[0].schedule` が示される

#### Scenario: 項目が無い設定
- **WHEN** `<projects[].checks>` の無い設定を読む
- **THEN** 誤りにならず、検査は実行されない

### Requirement: 検査のラベルの設定
検査のissueに付けるラベルの名前は `<labels.check>` で変えられ、既定は `agent:check` でなければならない（MUST）。
`<labels.check>` が状態ラベルのどれかと同じとき、設定の誤りとしなければならない（MUST）。

#### Scenario: 状態ラベルと同じ名前
- **WHEN** `labels.check` に `agent:ready` を書いた設定を読む
- **THEN** 誤りになる

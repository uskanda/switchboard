# Spec Delta

## ADDED Requirements

### Requirement: 失敗からの自動の開始
検査に `on_failure` が書かれているとき、エージェントは、その検査が失敗したら、検査のissueに始めるラベルを付けなければならない（MUST）。`plan` では計画を始めるラベル、`ready` では着手のラベルを付ける。
エージェントがラベルを付けるのは、issueを作るときと、状態ラベルの無い開いたissueで失敗の内容が変わったときに限らなければならない（MUST）。
`on_failure` が書かれていない検査では、エージェントは始めるラベルを付けてはならない（MUST NOT）。

#### Scenario: 設定した検査が失敗する
- **WHEN** `on_failure: plan` の検査が失敗し、その検査の開いたissueが無い
- **THEN** エージェントは `agent:check` と `agent:plan` の付いたissueを作り、計画の実行が始まる

#### Scenario: 既定の検査が失敗する
- **WHEN** `on_failure` の無い検査が失敗する
- **THEN** エージェントは `agent:check` だけの付いたissueを作り、実行は始まらない

#### Scenario: 実行が始まったissueで失敗が変わる
- **WHEN** 状態ラベルの付いた検査のissueがあり、検査が前と違う失敗をする
- **THEN** エージェントはコメントだけを書き、ラベルを変えない

### Requirement: 自動の開始の回数の上限
エージェントは、1つの検査が直近の7日間に自分で始めた回数が `max_starts_per_week` に達しているとき、始めるラベルを付けてはならない（MUST NOT）。
このとき、エージェントは、ラベルを付けなかった理由をissueに書かなければならない（MUST）。

#### Scenario: 直しが新しい失敗を生む
- **WHEN** `max_starts_per_week: 1` の検査が実行を始め、そのissueが閉じられた後に、同じ週のうちにもう一度失敗する
- **THEN** エージェントは始めるラベルの無いissueを作り、本文に上限に達したことを書く

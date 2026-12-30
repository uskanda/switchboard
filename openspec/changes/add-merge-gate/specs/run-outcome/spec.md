# Spec Delta

## ADDED Requirements

### Requirement: 完了のマーカーの検証の印
実行が `done` を宣言し、エージェントがその実行で `verify_command` を実行して成功したとき、完了のコメントのマーカーは `verify=passed` を持たなければならない（MUST）。
次のどちらかのとき、完了のコメントのマーカーは `verify` を持ってはならない（MUST NOT）。`verify_command` が空のときと、エージェントがその完了のために `verify_command` を実行していないときである。
`verify_command` を始めるときのworktreeが、コミットと違う中身のときも、完了のコメントのマーカーは `verify` を持ってはならない（MUST NOT）。違う中身とは、コミットしていない変更か、追跡していないファイルがあることである。gitが無視するファイルは数えない。

#### Scenario: 検証が成功する
- **WHEN** `verify_command` のあるプロジェクトで、実行が `done` を宣言し、検証が成功する
- **THEN** 完了のコメントのマーカーに `verify=passed` がある

#### Scenario: コミットしていないファイルがある
- **WHEN** 実行が、コミットしていないファイルをworktreeに残して `done` を宣言し、検証が成功する
- **THEN** 完了のコメントのマーカーに `verify` は無い

#### Scenario: 検証が無い
- **WHEN** `verify_command` の無いプロジェクトで、実行が `done` を宣言する
- **THEN** 完了のコメントのマーカーに `verify` は無い

### Requirement: 外からpushされたコミットの完了の印
エージェントが、外からpushされたコミットの完了のコメントを投稿するとき、マーカーは `origin=outside` を持たなければならない（MUST）。
エージェントの実行がpushしたコミットの完了のコメントのマーカーは、`origin` を持ってはならない（MUST NOT）。

#### Scenario: 人がpushしたコミットの完了
- **WHEN** 人がissue 12のPRのブランチにコミット `8739520` をpushし、そのCIが通る
- **THEN** エージェントが投稿する完了のコメントのマーカーに、`sha=8739520` と `origin=outside` がある

## MODIFIED Requirements

### Requirement: 自動で直す回数
エージェントは、CIの失敗、non-fast-forward、変更要求の衝突、判定役の止める指摘のどれで始めた直す実行も、1つのissueの直した回数として合わせて数えなければならない（MUST）。
直した回数は、最後のリセットより後の、`reason=fix` のマーカーを持つエージェントの着手のコメントの数とする。
信頼済みの人のコメントか始めるラベルで実行が始まったとき、その時点でリセットする。

#### Scenario: 人の返信で数え直す
- **WHEN** 2回の直しの後で `waiting(reason=ci)` になったissueへマスターが返信する。その実行が完了した後で、CIがまた失敗する
- **THEN** 直す実行が始まり、着手のコメントは「（1/2）」と書く

#### Scenario: CIの直しの後で衝突する
- **WHEN** `<agent.max_fix_attempts>` が2の設定で、CIの失敗を1回直して完了した後で、PRがbaseと衝突する
- **THEN** 衝突を直す実行が始まり、着手のコメントは「（2/2）」と書く

#### Scenario: CIの直しの後で判定役が指摘する
- **WHEN** `<agent.max_fix_attempts>` が2の設定で、CIの失敗を1回直して完了した後で、判定役が止める指摘を出す
- **THEN** 指摘を直す実行が始まり、着手のコメントは「（2/2）」と書く

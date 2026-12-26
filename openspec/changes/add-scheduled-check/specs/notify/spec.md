# Spec Delta

## ADDED Requirements

### Requirement: 定期検査の通知
通知の設定があるとき、エージェントは、検査のissueを作ったときと、検査のissueにコメントしたときに、Telegramに1通送らなければならない（MUST）。
通知には、失敗か成功か、検査の名前、プロジェクト、issueのURLを書く。検査の出力は書かない。

#### Scenario: 検査が失敗する
- **WHEN** 検査が失敗してissueが作られる
- **THEN** 検査の名前とissueのURLを含む通知が1通送られる

#### Scenario: 同じ失敗が続く
- **WHEN** 次の検査が同じ内容で失敗する
- **THEN** 通知は送られない

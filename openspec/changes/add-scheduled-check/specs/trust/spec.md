# Spec Delta

## ADDED Requirements

### Requirement: 検査のissueの識別
エージェントは、次の2つを満たすissueだけを、定期検査のissueとして扱わなければならない（MUST）。作成者が、そのプロジェクトの `agent_identity` のユーザーIDと一致する。本文に検査のマーカーを持つ。
ラベルの有無だけで、検査のissueと決めてはならない（MUST NOT）。

#### Scenario: 第三者がマーカーをまねる
- **WHEN** 信頼済みでないユーザーが、検査のマーカーを本文に書いたissueを作る
- **THEN** 検査のissueとして扱われず、`agent:ready` を付けても実行は始まらない

#### Scenario: エージェントと人が同じアカウント
- **WHEN** `agent_identity` が `trusted_authors` にもある構成で、検査がissueを作る
- **THEN** そのissueは、マーカーによって検査のissueとして扱われ、本文は指示として採用されない

## MODIFIED Requirements

### Requirement: issue本文の採用
issue本文の作成者が信頼済みでないとき、エージェントは実行を始めてはならない（MUST NOT）。ただし、定期検査のissueは、本文をデータとしてだけ渡すので、作成者が信頼済みでなくてもよい。
issue本文が編集されていて、最後の編集者が信頼済みでないとき、エージェントは実行を始めてはならない（MUST NOT）。

#### Scenario: 第三者が本文を編集した
- **WHEN** 信頼済みのユーザーが作ったissueの本文を、信頼済みでないユーザーが編集し、その後に `agent:ready` が付く
- **THEN** 実行は始まらず、判定と理由が監査ログに記録される

#### Scenario: 第三者が検査のissueを編集した
- **WHEN** 定期検査のissueの本文を、信頼済みでないユーザーが編集し、その後に `agent:ready` が付く
- **THEN** 実行は始まらず、判定と理由が監査ログに記録される

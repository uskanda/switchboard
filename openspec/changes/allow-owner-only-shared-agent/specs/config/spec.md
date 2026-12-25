# Spec Delta

## MODIFIED Requirements

### Requirement: 認証を設定したときのエージェントの身元
`<inbox.auth>` に `<member_groups>` か `<admin_groups>` を書いたとき、エージェントの身元は、同じフォージの `trusted_authors` にあってはならない（MUST NOT）。エージェントの身元は、フォージの `agent_identity` と、プロジェクトごとの `agent_identity` である。あれば、設定の誤りとしなければならない（MUST）。
グループを書かず `<owner>` だけを書いたときは、エージェントの身元が `trusted_authors` にあっても受け付けなければならない（MUST）。

#### Scenario: エージェントが人のアカウントで投稿する構成
- **WHEN** `<inbox.auth>` に `<member_groups>` があり、`forges.gitlab.agent_identity` と `trusted_authors.gitlab` に同じ `alice` がある
- **THEN** コマンドは0以外の終了コードで終わり、認証を使うときはエージェントにbotの身元が要ると報告する

#### Scenario: 所有者だけがログインする構成
- **WHEN** `<inbox.auth>` にグループが無く `<owner>` が `alice` で、`forges.gitlab.agent_identity` と `trusted_authors.gitlab` に同じ `alice` がある
- **THEN** 設定は受け付けられる

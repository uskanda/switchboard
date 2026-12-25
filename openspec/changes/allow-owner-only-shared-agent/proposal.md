# Proposal: allow-owner-only-shared-agent

## Why

`inbox.auth` を書くと、エージェントの身元が `trusted_authors` にある設定は誤りになる（ADR-061）。複数の人で共有するとき、人の返答とエージェントの投稿を見分けるためである。1人で使う構成では、エージェントも本人も同じアカウントで動くことが多く、見分ける相手がいないのに、botを作らないとログインを使えない。

## What Changes

- `member_groups` と `admin_groups` を書かず、`owner` だけを書いた `inbox.auth` では、エージェントの身元が `trusted_authors` にあっても受け付ける
- 同じ構成で、ADR-056の特例（再開の印の無い始めるラベルを人のものとして扱う）を使う
- グループを1つでも書いた構成の動きは変えない

## Capabilities

### Modified Capabilities

- `config`：認証を設定したときのエージェントの身元
- `trust`：認証を設定した構成での始めるラベル

## Impact

- `internal/config`、`internal/agent`
- 文書：`docs/GUIDE.md`、`docs/GUIDE.ja.md`、`docs/DECISIONS.md`（ADR-084）

# Tasks

## 1. 実装

- [x] 1.1 `internal/config` に `OwnerOnly()` を足し、エージェントの身元の検査をグループのある構成に限る
- [x] 1.2 `internal/agent` の始めるラベルの判定で、`owner` だけの構成にADR-056の特例を使う

## 2. 文書

- [x] 2.1 ADR-084、`docs/GUIDE.md`、`docs/GUIDE.ja.md` を直す

## 3. 通しの確認

- [ ] 3.1 実際のGitLabのログインで、所有者が一覧を開き、`agent:ready` で実行が始まることを確かめる

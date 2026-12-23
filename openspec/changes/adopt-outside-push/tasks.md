# Tasks

## 1. 見張り

- [x] 1.1 `ciwatch_test.go`に、外からpushされたコミットのCIが通ると`sha=<新しいhead>`で`fix=`の無い完了が1回だけ付くテスト、CIが失敗すると何も書かずに見張りをやめるテスト、再起動の後に拾い直すテストを書き、失敗するのを確かめる
- [x] 1.2 `checkWatch`でheadが動いたときに`adopt`で新しいheadを見張り、`ciOver`で完了を作って`writeAdoptDone`で投稿する。CIの失敗と衝突では見張りをやめる。完了の文（英日）を足す
- [x] 1.3 人のpushで見張りをやめる前提だった`ciwatch_test.go`と`conflict_test.go`のテストを、拾った後で見張りをやめるように直し、`go test ./internal/agent/...`が通ることを確かめる

## 2. 文書

- [x] 2.1 `docs/DECISIONS.md`にADR-078を足し、ADR-044から参照する
- [x] 2.2 `docs/GUIDE.md`と`docs/GUIDE.ja.md`のCIの見張りの節を直す

## 3. 全体の確認

- [x] 3.1 `go vet ./...`と`go test -race ./...`が通ることを確かめる

# Tasks

## 1. 設定

- [x] 1.1 `web/internal/webconfig` に `tls` と `public_url` を足し、`Origin()` を作る。`webconfig_test.go` で、既定、`tls`、`public_url`、断る形を確かめる

## 2. サーバー

- [x] 2.1 `web/internal/server` の `Host` と `Origin` の検査、戻り先を、`Origin` の欄に合わせる。`origin_test.go` で確かめる
- [x] 2.2 `https://` のときに、cookieに `Secure` を付け、`Strict-Transport-Security` を返す。`origin_test.go` で確かめる
- [x] 2.3 `web/cmd/switchboard-web` で、証明書を読んでHTTPSで待つ。読めない証明書で起動を断ることを `main_test.go` で確かめる

## 3. 文書

- [x] 3.1 `docs/DECISIONS.md` にADR-078を足す
- [x] 3.2 `docs/GUIDE.md` と `docs/GUIDE.ja.md`、`docs/SECURITY.md` と `docs/SECURITY.ja.md` を直す

## 4. 通しの確認

- [x] 4.1 `web` のモジュールで `go vet ./...` と `go test -race ./...` が通ることを確かめる
- [ ] 4.2 `make verify` が通ることを確かめる（フロントエンドとアプリの検査を含む。2026-12-19の作業では動かしていない）
- [ ] 4.3 実際の証明書と、実際のGitLabのログインで確かめる
- [ ] 4.4 grillingの表を、issueの持ち主が承認する

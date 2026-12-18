# Proposal: add-web-https

## Why

受信箱のWeb表示（`switchboard-web`）は、HTTPでだけ待つ。セッションのcookieが平文で流れる（`docs/SECURITY.md` のT10、issue #155）。

リバースプロキシの後ろに置いた構成では、別の問題もある。Web表示は、ログインの戻り先を `http://<listen>/auth/callback` で作る。`listen` が `127.0.0.1:8783` だと、GitLabはブラウザを `127.0.0.1` へ戻すので、GitLabのログイン（`inbox.auth`）が使えない。プロキシは、`Host` と `Origin` を `listen` の値に書き換えないと、返答を通せない。

## What Changes

- `web.yaml` に `tls.cert` と `tls.key` を足す。書くと、`listen` のアドレスでHTTPSで待つ
- `web.yaml` に `public_url` を足す。書くと、`Host` と `Origin` の検査、ログインの戻り先が、この値に従う
- ブラウザから見えるアドレスが `https://` のとき、cookieに `Secure` を付け、`Strict-Transport-Security` を返す
- どちらも書かない構成の動きは変えない

## Impact

- `web/internal/webconfig`、`web/internal/server`、`web/cmd/switchboard-web`
- 仕様：`web`（待ち受けのアドレス、返答）、`web-auth`（戻り先、cookie）
- 文書：`docs/GUIDE.md`、`docs/GUIDE.ja.md`、`docs/SECURITY.md`、`docs/SECURITY.ja.md`、`docs/DECISIONS.md`（ADR-078）
- 核（`switchboard`）、受信箱のAPI、フロントエンド、Androidのアプリのコードは変えない

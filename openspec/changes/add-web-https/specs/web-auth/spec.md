# Spec Delta

## ADDED Requirements

### Requirement: 戻り先とcookieは、ブラウザから見えるアドレスに従う
ログインの戻り先は、ブラウザから見えるアドレス（仕様 `web` の「ブラウザから見えるアドレス」）の `/auth/callback` としなければならない（MUST）。既存の要件にある `http://<listen>/auth/callback` は、`tls` も `public_url` も無いときの値である。
ブラウザから見えるアドレスが `https://` で始まるとき、Web表示は、セッションのcookieと、戻る先を覚えるcookieに `Secure` を付け、応答に `Strict-Transport-Security` を付けなければならない（MUST）。`http://` で始まるときは、どちらも付けてはならない（MUST NOT）。
`<inbox.auth>` があっても、Web表示はHTTPSを必須にしない。

#### Scenario: 名前で開いてログインする
- **WHEN** `public_url` が `https://inbox.example.test` の構成で、`/auth/login` を開く
- **THEN** 受信箱のサービスに渡る戻り先は `https://inbox.example.test/auth/callback` である

#### Scenario: HTTPSでログインする
- **WHEN** `public_url` が `https://inbox.example.test` の構成で、ログインが済む
- **THEN** セッションのcookieに `Secure` が付く

#### Scenario: HTTPでログインする
- **WHEN** `tls` も `public_url` も無い構成で、ログインが済む
- **THEN** セッションのcookieに `Secure` は付かない

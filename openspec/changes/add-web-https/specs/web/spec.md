# Spec Delta

## MODIFIED Requirements

### Requirement: 返答
1件の画面から送った返答を、`<switchboard-web>` は `<inboxapi>` で投稿しなければならない（MUST）。待ちでないと返されたら、そのことを画面に示す。
返答のPOSTについて、`<switchboard-web>` は、`Origin` と `Host` が、ブラウザから見えるアドレスと一致することを確かめなければならない（MUST）。一致しないか、`Origin` が無いときは、投稿せずに403を返す。ブラウザから見えるアドレスは、「ブラウザから見えるアドレス」の要件が決める。

#### Scenario: 外のWebページから送られる
- **WHEN** 別のオリジンのWebページが、WUIの返答のURLへPOSTを送る
- **THEN** 403が返り、issueには何も投稿されない

#### Scenario: 別の名前で届く
- **WHEN** `Host` がブラウザから見えるアドレスと違う名前の返答のPOSTが届く
- **THEN** 403が返り、issueには何も投稿されない

## ADDED Requirements

### Requirement: HTTPSで待つ
`<web.yaml>` に `tls.cert` と `tls.key` があるとき、`<switchboard-web>` は、`<listen>` のアドレスでHTTPSで待たなければならない（MUST）。無いときは、HTTPで待つ。
片方だけがあるとき、パスが絶対パスでないとき、証明書か鍵を読めないとき、`<switchboard-web>` は起動を拒まなければならない（MUST）。

#### Scenario: 読めない証明書
- **WHEN** `tls.cert` に無いファイルを書いて `<switchboard-web>` を起動する
- **THEN** 起動せず、証明書を読めないことを報告する

### Requirement: ブラウザから見えるアドレス
`<switchboard-web>` は、ブラウザから見えるアドレスを1つだけ持たなければならない（MUST）。`<web.yaml>` に `public_url` があればその値、無ければ `<listen>` のアドレスである。後者は、`tls` があれば `https://`、無ければ `http://` で始まる。
`<switchboard-web>` は、`Host` がこのアドレスと違う要求を、読み取りも含めて421で断らなければならない（MUST）。
`public_url` が `http://` か `https://` で始まらないとき、パス、クエリ、利用者、既定のポートを含むとき、`tls` があるのに `https://` で始まらないとき、`<switchboard-web>` は起動を拒まなければならない（MUST）。
`<switchboard-web>` は、`X-Forwarded-Host` などの転送のヘッダで、このアドレスを決めてはならない（MUST NOT）。

#### Scenario: 名前で開く
- **WHEN** `public_url` に `https://inbox.example.test` を書き、`Host` が `inbox.example.test` の一覧の要求が届く
- **THEN** 一覧が返る

#### Scenario: public_urlを書いたあとに、listenのアドレスで開く
- **WHEN** `public_url` に `https://inbox.example.test` を書き、`Host` が `<listen>` のアドレスの要求が届く
- **THEN** 421が返る

#### Scenario: 既定のポートを書く
- **WHEN** `public_url` に `https://inbox.example.test:443` を書いて `<switchboard-web>` を起動する
- **THEN** 起動せず、ポートを外して書くよう報告する

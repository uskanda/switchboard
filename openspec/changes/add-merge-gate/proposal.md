# Proposal

## Why

エージェントが完了したPR/MRは、人が受信箱で「マージ」を押すまで入らない（ADR-043）。任せているプロジェクトでも、完了のたびに人の1手が残る。マージを書き手の実行に持たせると、プロンプトインジェクションを受けた実行が、自分の変更を入れられる。マージの資格情報を今も持ち、書き手のsandboxから届かない受信箱のサービスに、関門を置く。

## What Changes

- プロジェクトの設定に `merge` を足す。値は `always`、`auto`、`never` で、書かなければ `never` である。全体の既定を決めるキーは置かない。値は設定ファイルにだけ書ける。
- `merge` が `never` でないプロジェクトでは、エージェントが、完了のコミットのCIの後に判定役の実行を1回動かす。判定役は、書き手のセッションを引き継がない、読み取りだけの実行である。答えは、マーカーを付けたコメントでissueに残る。
- 判定役が止める指摘を出したら、エージェントは直す実行を始める。回数は `agent.max_fix_attempts` で数え、超えたら `waiting(reason=review)` にする。
- 受信箱のサービスに関門を足す。関門は、完了のissueを `inbox.refresh_interval` ごとに調べ、条件が全部そろったPR/MRを、受信箱のトークンでコミットを指定してマージする。`auto` では、統合先のブランチの `.claude/merge-rules.json` と、判定役の文脈判断も求める。
- 関門は、マージしたPR/MRに記録のコメントを1つ書く。マージしなかった理由は、受信箱の一覧と監査ログに出す。関門のマージと段階の引き下げは、プッシュ通知で知らせる。
- 止める仕組みを足す。全体のスイッチ、プロジェクトごとの1日の上限、記録だけの設定、段階の引き下げである。Web表示とアプリからは、止める操作だけができる。再開と段階の戻しは、端末のCLIで行う。
- 完了のマーカーに、検証の成功の印（`verify=passed`）を足す。CIの無いリポジトリで、関門が使う。
- **BREAKING** ではない。`merge` を書かない設定の動きは、今までと変わらない。

## Capabilities

### New Capabilities

- `merge-gate`: 受信箱のサービスが、設定に書いたプロジェクトで、判定を通った完了のPR/MRをマージする。条件、記録、止める仕組み、段階の引き下げを含む。
- `merge-review`: エージェントが、完了のコミットを判定役の実行に読ませ、答えをissueに残す。止める指摘からの直しを含む。

### Modified Capabilities

- `config`: `projects[].merge`、`projects[].merge_observe`、`inbox.merge_gate`、`agent.review` を足す。
- `run-outcome`: 完了のマーカーに検証の成功の印を足す。直した回数に、判定役の指摘からの直しを数える。
- `inbox-api`: 一覧と詳細に関門の状態を足す。関門を止める操作を足す。
- `web`: 完了の項目に関門の状態を出す。関門を止める操作を足す。
- `push-notify`: 関門のマージと、段階の引き下げを知らせる。

## Impact

- 受信箱のサービス：`internal/inboxserve`（関門の周期の処理、止める操作）、新しい `internal/gate`（判定と状態）、`internal/push`（通知の種類）。
- エージェント：`internal/agent`（判定役の実行の開始と書き戻し、直す実行）。`internal/prompt`（判定役への指示）と `internal/marker`（新しい項目）も変える。
- フォージ：`internal/forge` と2つのアダプタ。変更ファイルの一覧、統合先のブランチのファイル、統合先のコミットの一覧を読む操作を足す。マージの結果として、統合先に入ったコミットを返す。
- 設定：`internal/config`。CLIに `inbox gate` のサブコマンドを足す。
- Web表示とアプリ：`web/ui` と `app`。
- 文書：次のものを直す。
  - `docs/DECISIONS.md`（ADR-089）と `AGENTS.md`（不変条件を1行）。この計画と一緒に入れる
  - `docs/ARCHITECTURE.md` の4.4、`docs/SPEC.md`、`docs/ROADMAP.md`（検証項目）
  - `docs/GUIDE.md` と `docs/GUIDE.ja.md`、`docs/SECURITY.md` と `docs/SECURITY.ja.md`、紹介ページ
- トークンの権限は増やさない。受信箱のトークンは、今もマージの権限を持つ。
- 判定役の実行の分だけ、AIサービスの利用量が増える。`merge` を書いたプロジェクトでだけ増える。

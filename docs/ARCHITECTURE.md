# アーキテクチャ

## 1. 全体像

```
            ┌──────────── マスター（スマホ / PC）────────────┐
            │  switchboard inbox / reply   または フォージUI │
            └───────────────┬────────────────────────────────┘
                            │ issue コメント投稿
                            ▼
                 ┌─────────────────────┐   webhook（署名付き）   ┌──────────────────┐
                 │  GitHub / GitLab     │ ─────────────────────▶ │  中継（relay）    │
                 │  issue・ラベル・コメント│                       │  署名検証・重複排除 │
                 └─────────▲───────────┘                        │  ID通知のみ        │
                           │                                     └────────┬─────────┘
          本文はローカルが │ 自分のトークンで再取得                         │ SSE / WebSocket
          コメント・ラベル │ （エージェントが書き戻す）                    │ （ローカルから外向き接続）
                           │                                              ▼
            ┌──────────────┴──────────── 各端末（systemd 常駐）──────────────────────┐
            │  ┌───────────────────────┐  起動   ┌────────────────────────────┐   │
            │  │ ローカルエージェント       │ ─────▶ │ Claude Code（sandbox）       │   │
            │  │ 投稿者検証・issue対応表   │ ◀───── │ claude -p（必要時 --resume）│   │
            │  │ push・PR・コメント・ラベル │  終了   └────────────────────────────┘   │
            │  └───────────────────────┘  （宣言の JSON と worktree を検査）         │
            └──────────────────────────────────────────────────────────────────┘
```

## 2. コンポーネント

### 2.1 中継（relay）— Phase 4 以降
- 役割：フォージからの webhook を受け、検証済みイベントの **ID だけ** を購読中のエージェントへ流す
- 入力：GitHub webhook（`issues`, `issue_comment`, `label`）、GitLab webhook（Issue Hook, Note Hook）
- 処理：
  1. 署名検証（GitHub: `X-Hub-Signature-256` の HMAC-SHA256、GitLab: `X-Gitlab-Token` の定数時間比較）
  2. 配信IDで重複排除（GitHub: `X-GitHub-Delivery`、GitLab: `X-Gitlab-Event-UUID`）
  3. ペイロードから `forge / project / issue番号 / event種別 / delivery_id` だけを抽出し、残りは破棄
  4. 購読中のエージェントへ配信（SSE を第一候補）
- 保持しないもの：本文・コメント・タイトル・ユーザー名・フォージのトークン
- 配置：Tailscale 内の常時稼働機（自宅サーバー等）。webhook 受信口のみ公開が必要なため、Tailscale Funnel や Cloudflare Tunnel の利用を検討（ADR-007）

### 2.2 ローカルエージェント（agent）
- 役割：担当 issue の更新を検知し、検証のうえ Claude Code を実行する
- 更新検知：
  - ポーリングモード（既定）：対象リポジトリの issue を一定間隔で取得
  - 中継モード：中継の SSE を購読し、届いた ID について取得
  - 中継モードでも低頻度ポーリングを併用し、取りこぼしを照合（reconcile）する
- 処理：
  1. フォージ API から issue とコメントを **自分のトークンで** 取得
  2. 新着コメントの投稿者が `trusted_authors` に含まれるか検証。含まれなければ無視（ログのみ）
  3. issue → リポジトリ / 作業ディレクトリ / 端末 の対応を設定から解決。自端末の担当でなければ無視
  4. ラベルを `agent:running` に付け替え
  5. プロンプトを組み立て `claude -p` を実行（3 章）
- 定期検査：設定のcron式の時刻に、`base_branch` の先頭でコマンドを実行し、失敗を issue にする。`claude` は起動しない（ADR-085）
- 判定役：`merge` が `always` か `auto` のプロジェクトで、完了のコミットのCIが通ったあとに動く。読み取りだけの `claude -p` を新しいセッションで1回実行し、答えをissueにコメントする（4.6、ADR-089）
- 排他：同一 issue の同時実行を防ぐロック（端末内はファイルロック、端末間は担当端末の固定で回避）

### 2.3 書き戻し（エージェント）
- Claude Code のフックは使わない（ADR-063）。`claude -p` は人の入力を待って止まらず（ADR-019）、プロセスの終了が実行の終わりになる
- `claude -p` が終わると、エージェントが結果を書き戻す：
  - 待ち → issue に質問をコメントし `agent:waiting` に付け替え、隠しマーカーを付与
  - 完了 → push 前の検査を通してから push し、draft の PR/MR を作り、URL をコメントして `agent:done` に付け替え
- 実行の終わり方は、`--json-schema` の構造化出力（宣言）で受け取る。CLI の出力形式への依存は `internal/claudecode` に置く
- フォージへの書き込みはエージェントだけが行い、Claude の環境にはフォージのトークンも push の資格情報も渡さない（ADR-011）

### 2.4 受信箱（inbox）
- 役割：全プロダクト横断の `agent:waiting` 一覧と、そこからの返答
- 取得：
  - GitHub：Search API（`is:issue is:open label:agent:waiting` に `user:` / `org:` を付加）
  - GitLab：`GET /issues?scope=all&state=opened&labels=agent:waiting`
- 結果をマージし、コメント内の隠しマーカーから端末名・待ち開始時刻を抽出して表示
- 返答は issue コメント投稿のみ（応答経路の一本化）
- 中継には依存しない。中継が止まっていても受信箱は動く
- 関門：受信箱のサービスが、`merge` が `always` か `auto` のプロジェクトの完了のissueを判定する。判定は、フォージの一覧を読むたびに行う。判定の中身は `internal/gate` の状態を持たない関数で、フォージの読み取りは `internal/inbox` と `internal/inboxserve` が受信箱のトークンで行う。この版は、判定を記録するだけで、マージしない（4.7、ADR-089）
- Androidのアプリ（`app/`）は、受信箱のWeb表示をWebViewで開く。`inbox.notify.fcm` があるとき、受信箱のサービスは画面が無くても一覧を取り直し、新しく待ちか完了になったissueをFCMでアプリに知らせる。通知に載せるのは参照、理由、タイトルだけである。計画の承認待ちの通知の「承認」は、アプリを開かずに承認の語を投稿する（ADR-047）

## 3. Claude Code の起動方針

- 基本は **毎回まっさらな文脈で起動**し、状態は issue（本文・コメント）とリポジトリ内のファイルから読ませる
- 同じ端末で直前のセッションが新しい場合のみ `--resume <session-id>` を使う（最適化）。使えない・失敗した場合は通常起動にフォールバック
- 起動時に渡すもの：
  - issue の本文と、信頼済み投稿者のコメント（それ以外は除外、または「参考データ」として明示的に区切る）
  - リポジトリの CLAUDE.md
  - switchboard 用の追加指示（待ちになる条件、質問の書き方、禁止操作）
- 権限：許可ツールを明示した設定ファイルを実行ごとに作る。gitはsandboxの外で動かすので、許すサブコマンドを並べる。読むだけのものと、worktreeの中だけを変える `mv`、`rm`、`restore`、`stash` を既定で許し、`fetch` と `config` は許さない。利用者が足す許可は、設定ファイルの `allow_tools_extra` と、`permissions/` の下のファイルの2つである。後者は受信箱のWeb表示から足し、全体、プロジェクト、issueの単位で設定のディレクトリに置く。ファイルの許可は、ファイルを書く実行にだけ渡す（ADR-076）。main への push・マージ・リリースは、権限の拒否の規則ではすり抜けられる（V5）ので、それに頼らない。push はエージェントだけが issue のブランチに行い、Claude の環境には資格情報を渡さない。防壁は sandbox（ADR-057）と、push 前の検査（保護パス、秘密、ブランチ）である（ADR-063）
- 作業場所：issue ごとに git worktree（`switchboard/issue-<n>` ブランチ）を切る

## 4. 処理フロー

### 4.1 着手
1. 人間が issue に `agent:ready` を付ける
2. エージェントが検知 → 投稿者・担当端末を検証 → `agent:running`
3. worktree を作成し `claude -p` を実行

### 4.2 応答待ち
1. Claude が人間の判断を必要とし、質問を宣言して終了
2. エージェントが質問をコメントし `agent:waiting` に付け替え
3. 受信箱に表示される

### 4.3 応答
1. マスターが `switchboard reply` またはフォージ UI で返答
2. webhook → 中継 → エージェント（またはポーリング）で検知
3. エージェントが本文を再取得・投稿者検証 → `agent:running` → 再実行

### 4.4 完了
1. Claude が issue のブランチにコミットし、完了を宣言して終了
2. エージェントが push 前の検査を通して push し、draft の PR/MR を作り、URL をコメントして `agent:done`
3. マージは人間が行う。受信箱のWeb表示の「マージ」のボタンからも行え、そのときは受信箱のサービスが受信箱のトークン（人の身元）でdraftを解除してマージする。issueのcloseはPR/MRの `Closes #N` に任せる（ADR-043）
4. 押したマージがPR/MRとbaseの衝突で断られたときは、受信箱のサービスが依頼を状態ディレクトリの `inbox/automerge.json` に覚える。そのあとエージェントの直す実行が、新しいdone（マーカーに `fix=<ci|push|conflict|base>`）を投稿する。PR/MRのheadがそのコミットなら、受信箱のサービスがそのコミットを指定してマージする。headがdoneの `sha` と違う状態は2分まで待つ（ADR-075）。依頼は `inbox.refresh_interval` ごとに、画面がつながっていなくても調べる。押したあとに人の指示の実行が入ったとき、issueやPR/MRが閉じたとき、`waiting` に移ったとき、人がpushしたときは打ち切る。判定役の指摘を直す実行のdone（`fix=review`）でも打ち切る（ADR-090）。WUIの詳細のペインから取り消せる（ADR-048）

### 4.5 CIとpushの失敗（ADR-041）
1. 完了のコメントのマーカーに、pushしたコミット（`sha`）と変更要求の番号（`cr`）を書く
2. エージェントは `poll_interval` ごとに、そのコミットのCI（GitHub Actionsのjobとcommit status、GitLabのpipelineのjob）を読む。見張りの対象は端末に記録せず、照合のたびに `agent:done` のissueのマーカーから作り直す
3. CIが全部終わって失敗があれば、失敗したjobのログの末尾を非信頼のデータとして渡し、直す実行を始める（`agent:done` → `agent:running`）。上限を超えたら `waiting(reason=ci)`
4. pushがnon-fast-forwardで拒否されたら、リモートのブランチをfetchし、同じ実行の枠のまま直す実行に引き継ぐ。権限と規則による拒否は `waiting(reason=push)`
5. CIの失敗と衝突では、直す実行の前にbaseの先頭のCIを読む。失敗したチェックがどれもbaseでも失敗していれば（衝突ではbaseが赤なら）、直す実行を始めず、回数にも数えずに待つ。待ち始めに `state=note reason=base` のコメントを1回書く。baseは `poll_interval` ごとにプロジェクトとbaseの組で1回だけ読む。緑に戻ったら、エージェントがClaudeを起動せずにbaseをmergeしてpushし、`fix=base` のdoneを投稿する。衝突したら衝突を直す実行に回す（ADR-075）

### 4.6 判定役の実行（ADR-089、ADR-090）
1. `merge` が `always` か `auto` のプロジェクトで、エージェント自身の完了のコミットのCIが失敗なく全部終わると、エージェントは判定役の実行を1回始める。CIの無いリポジトリでは、CIを待つのをやめたときに始める。外からpushされたコミット（`origin=outside`）、別の端末が作った完了、時間切れで終わった見張り、`never` のプロジェクトでは始めない
2. 判定役の対象は端末に記録しない。エージェントは、issueの最新のdoneのマーカーと、その後の判定役のマーカー（`state=note reason=review`、同じ `sha` と `cr`）から、動かすかどうかを決める。マーカーが既にあるコミットでは動かさない
3. 判定役は、新しいセッションである。完了のコミットを取り出した専用のworktree（`review-<issueの番号>`）で動き、issueのworktreeは使わない。ツールは `Bash`、`Read`、`Glob`、`Grep` で、利用者が足した許可とWebへの出口は渡さない。渡すものは、issueの題と本文、信頼済みの人のコメント、baseのブランチ、コミットである。`auto` では、baseのブランチの `.claude/merge-rules.json` の `notes` も渡す。書き手の完了のコメントは渡さない
4. エージェントは、このworktreeを実行のたびに作り、実行の後に消す。判定役がそこに何かを書いていたら、答えを捨てる。起動の前には、PR/MRがopenで、headが完了のコミットであることも確かめる
5. 答えは `--json-schema` の宣言で受ける。エージェントは、値を確かめてから、自分でマーカーを書いたコメントを投稿する。ラベルは変えない。答えが無いか形が違うときは、`result=error` のコメントを投稿し、足りない値を補わない
6. 止める指摘（`blocking`）が1件以上あれば、エージェントは直す実行を始める（`agent:done` → `agent:running`）。指摘は非信頼のデータとして渡す。doneのマーカーは `fix=review` を持つ。回数は `agent.max_fix_attempts` で数え、上限を超えたら `waiting(reason=review)`。直す実行がコミットを変えなかったときも、同じコミットをもう一度は判定せず、`waiting(reason=review)` にする
7. 判定役の実行は、実行の枠を1つ使い、issueのロックを持つ。判定の間にそのissueの実行が始まろうとすると、エージェントは判定役を止めて答えを捨てる

### 4.7 関門の判定（ADR-089）
1. 受信箱のサービスは、フォージの一覧を読むたびに、関門の対象の完了のissueを判定する。関門の対象のプロジェクトがあり、関門が止まっていない間は、Web表示が開いていなくても、`inbox.refresh_interval` ごとに一覧を読む
2. `inbox.merge_gate.enabled` が `false` のときと、`inbox.auth` にグループを書いた共有の受信箱では、関門はフォージを読まない。一覧には、理由 `stopped` か `shared_inbox` が出る
3. 関門は、issueのスレッドを読み、マーカーから値を取る。最新のdoneのマーカーと、その後の判定役のマーカーである。投稿の編集者、完了の後の信頼済みの人のコメント、定期検査のissueの人のコメントも、スレッドから決める
4. 関門は、判定に要るものを、要る順に1つずつフォージから読む。順は、PR/MRの状態、変更したファイルの一覧、完了のコミットのCI、統合先の先頭のCI、統合先のブランチの `.claude/merge-rules.json` である。先の条件で止まる変更では、後の読み取りをしない
5. 読めなかったものは、マージしない側に倒す。一覧が切り詰められたとき、モードを読めないとき、ルールのファイルを読めないときである。フォージの利用上限に当たったときは、判定を出さず、上限が戻るまでそのフォージを読まない
6. 関門は、スレッドの値、変更したファイルの一覧、ルールのファイルを覚える。それぞれ、一覧のissue、PR/MRのhead、統合先の先頭が変わるまで使う。覚えた判定は、issueが変わったとき、理由がCIか衝突の計算の待ちのとき、10分たったときに、もう一度確かめる。フォージが答えなかった読み取りに基づく判定は1分後に、設定を読み直した後は次の一覧で、もう一度確かめる
7. 判定が変わると、受信箱のサービスは、状態ディレクトリの `inbox/gate-observe.jsonl` に1行を足し、監査ログに `gate.hold` を残す。どちらも、issueの参照、PR/MRの番号、コミット、段階、理由だけを持つ
8. 一覧の要素と詳細は、段階、判定、理由、判定した時刻を `gate` に持つ。この版では、どのプロジェクトも記録だけで、条件が全部そろった変更は理由 `observe` で人に回る。受信箱のサービスは、関門のマージの呼び出しを持たない

## 5. ディレクトリ構成

```
switchboard/
├── AGENTS.md
├── README.md                   # 英語。日本語の版は README.ja.md（ADR-065）
├── README.ja.md
├── config/
│   └── switchboard.example.yaml
├── docs/                       # GUIDE と SECURITY は英語の版と .ja.md の日本語の版を持つ
├── cmd/switchboard/            # CLI エントリ（agent / inbox / reply / labels / relay / service / doctor）
├── inboxapi/                   # 受信箱のサービスと Web 表示の間の API（Unix ソケット）
├── internal/
│   ├── forge/                  # フォージの抽象と GitHub / GitLab / 偽のクライアント
│   ├── agent/                  # 検知・検証・実行・書き戻し
│   ├── claudecode/             # Claude Code の CLI・stream-json・設定の生成
│   ├── trust/                  # 投稿者と編集者の検証
│   ├── workspace/              # worktree、実行前と push 前の検査、push
│   ├── inbox/、inboxserve/     # 横断一覧の集約と受信箱のサービス
│   ├── gate/、gatelog/         # 関門の判定（状態を持たない関数）と、判定の記録
│   ├── relay/、relayclient/    # 中継サーバーとその購読
│   ├── marker/                 # 隠しマーカーの生成・解析
│   └── …                       # config、state、secret、service、doctor など
├── web/                        # 受信箱の Web 表示（switchboard-web、別モジュール）
├── app/                        # Android のアプリ（Web 表示を WebView で開く）
└── site/                       # 紹介ページ（GitHub Pages）。英語は index.html、日本語は ja/index.html
```

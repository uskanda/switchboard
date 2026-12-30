English: [GUIDE.md](GUIDE.md)

# switchboard 運用ガイド

インストールのあとの登録、設定、各機能の使い方をまとめる。全体の説明と前提は [README](../README.ja.md) にある。

## トークンの登録

GitHubのfine-grained personal access tokenを2つ作り、Secret Serviceに登録する。設定ファイルには、トークンを書かない。

| 用途 | 設定のキー | 権限（対象のリポジトリだけ） |
|---|---|---|
| エージェント（ラベル、コメント、push、PR、CIの見張り） | `token_ref` | Contents、Issues、Pull requestsの読み書き。Actions、Commit statusesの読み取り |
| 受信箱（一覧、返答、WUIからのマージ） | `inbox_token_ref` | Issues、Pull requests、Contentsの読み書き。Actions、Commit statusesの読み取り |

```bash
secret-tool store --label='switchboard github' service switchboard/github username token
```

```bash
secret-tool store --label='switchboard github inbox' service switchboard/github-inbox username token
```

どちらのコマンドも、トークンを標準入力から読む。トークンは `claude` には渡さない。

エージェントのトークンにActionsとCommit statusesの読み取りが無いと、エージェントはPRのCIを見張らない。ほかの動きは変わらない。`switchboard doctor` が警告を出す。

受信箱のトークンのPull requestsとContentsの書き込みは、受信箱のWeb表示から完了のPRをマージするために使う（ADR-043）。マージは人の身元で行い、フォージにも人のマージとして残る。今のトークンに足すときは、GitHubのトークンの設定で、Pull requestsとContentsを「Read and write」にして保存する。トークンの値は変わらないので、登録し直さなくてよい。足さないうちは、マージだけが「権限がありません」で断られる。

受信箱のトークンのActionsとCommit statusesの読み取りは、マージの確認ダイアログにCIの結果を出すために使う（ADR-050）。足し方は上と同じで、ActionsとCommit statusesを「Read-only」にする。足さないうちは、ダイアログに「CIを読む権限がありません」と出るだけで、マージはできる。`switchboard doctor` が警告を出す。

GitLabのプロジェクトを使うときは、GitLabのpersonal access tokenを `api` スコープで作り、同じように登録する。エージェント用と受信箱用に、同じトークンを登録してもよい。このトークンは自分の全プロジェクトを操作できる。エージェントの影響を1つのプロジェクトに限りたいときは、後述のプロジェクトごとの上書きで、Project Access Tokenを使う。GitLab 19.2以降のfine-grainedのトークンでも絞れるが、switchboardが使うすべてのAPIで動くかは確かめていない。

```bash
secret-tool store --label='switchboard gitlab' service switchboard/gitlab username token
```

```bash
secret-tool store --label='switchboard gitlab inbox' service switchboard/gitlab-inbox username token
```

## 設定

例をコピーして、`YOUR_GITHUB_USER`、端末の名前、プロジェクトのパスを書き換える。

```bash
mkdir -p ~/.config/switchboard
```

```bash
cp config/switchboard.example.yaml ~/.config/switchboard/config.yaml
```

書き換えたら、`doctor` で確かめる。トークン、ユーザーID、担当プロジェクトのリポジトリ、`claude` の版を順に調べ、問題があれば0以外の終了コードで終わる。

```bash
switchboard doctor
```

Phase 1では、エージェントの投稿も自分のアカウントで行う。`trusted_authors` には自分だけを書く。公開リポジトリも対象にできるが、`include_untrusted` は使えない（ADR-062）。`claude` は自分のOSユーザーのsandboxの中で動くため、詳しくは [SECURITY.ja.md](SECURITY.ja.md) を読むこと。

`switchboard doctor` は、トークンの権限も診断する。GitLabのトークンとGitHubのclassic PATはスコープを読み、足りなければ失敗、広すぎれば警告にする。GitHubのfine-grained PATは権限を返さないので、各プロジェクトのissue、PR、contentsを読めるかだけを試す。書き込みの権限は確かめられない。

### GitLab

設定例のうち、字下げしたコメントの行がGitLabの設定である。コメントを外し、`forges` の `gitlab` と、`trusted_authors` の `gitlab` を書く。`base_url` を省くと `https://gitlab.com` を使う。プロジェクトは `gl:group/project` の形で書き、サブグループを含む `gl:group/sub/project` も書ける。

GitLabの `internal` のプロジェクトは、インスタンスの全ユーザーが見てコメントできるため、公開のプロジェクトとして扱う。`doctor` は警告を出し、`include_untrusted: true` を拒否する。

### プロジェクトごとのエージェントの身元

エージェントの投稿とpushを1つのプロジェクトに限りたいときは、そのプロジェクトにProject Access Token（GitLab）か、そのリポジトリだけのトークンを作る。プロジェクトの設定に `token_ref` と `agent_identity` を組で書くと、そのプロジェクトのエージェントだけがそのトークンとbotの身元を使う。受信箱は、上書きにかかわらず、フォージの `inbox_token_ref` を使う。

```yaml
projects:
  - ref: gl:YOUR_GROUP/switchboard-sandbox
    path: ~/repos/switchboard-sandbox-gl
    host: ubuntu-a
    token_ref: switchboard/gitlab-sandbox-bot
    agent_identity: project_N_bot_XXXX   # the bot user of the project access token
```

## 使い方

対象のリポジトリに、状態ラベル（`agent:ready`、`agent:plan`、`agent:go`、`agent:running`、`agent:waiting`、`agent:done`）を作る。[定期検査](#定期検査)のあるプロジェクトには、`agent:check` も作る。既にあるラベルは作り直さない。

```bash
switchboard labels sync
```

担当プロジェクトの端末で、エージェントを動かす。Ctrl-Cで止まる。

```bash
switchboard agent run
```

issueに `agent:ready` を付けると、次のポーリングで `agent:running` になり、issueごとのworktreeで `claude -p` が動く。実行の終わりは2通りである。

- 質問を残したとき：質問のコメントが付き、`agent:waiting` になる。issueに返信すると、次のポーリングで再び実行する
- 完了したとき：`verify_command` と出力の検査を通れば、`switchboard/issue-<n>` ブランチをpushしてdraftのPRを作り、`agent:done` になる

`agent:done` のissueも、closeするまでは作業を続けられる。PRに問題があるときやコンフリクトしたときは、issueに返信すると、次のポーリングで再び実行する。実行は同じブランチに積み、開いたPRがあれば新しく作らずに使い続ける。そのときの完了のコメントは「PRを更新しました」になる。baseとの衝突は `git merge` で解消させ、rebaseはさせない。pushはforceなしのままである。

実行の間、エージェントは進捗のコメントを1つ投稿し、1分ごとに書き換えて1行ずつ足す。1行には、時刻、経過時間、使ったツールの名前と回数、`claude -p` が最後に書いたテキストの1行目（120文字まで）を書く。前の行と同じ内容なら足さない。ツールの入力と出力（コマンドの中身、ツールに渡したファイルのパス）は書かない。ただし、`claude -p` のテキストにファイルの名前があれば、目的の1行に出る。書き換えのたびに、秘密の検査と `comments.check_command` を通し、秘密を含むように見える行は伏せる。誰かが進捗のコメントを消したら、次の行で投稿し直す。1分より早く終わる実行には、進捗のコメントは付かない。進捗のコメントは、結果のコメントを投稿したあとと、実行を取り消したあとに消える。エージェントが落ちて残ったものは、再起動のあとの回復で消える。

フォージへの要求が一時的に失敗しても、issueは止まったままにならない。結果の書き戻しに失敗した実行は、ポーリングのたびに書き戻し直す。回数に上限は無い。書き戻し直す前にissueを読み直す。issueがcloseされているか、人がラベルを変えていたら、ラベルは変えない。その場合、未投稿の結果のコメントだけを投稿し、通知は送らない。評価の途中で失敗したissueも、次のポーリングで評価し直す。やり直すものがある間は、中継につながっていても `poll_interval` ごとにポーリングする。

別の端末から、エージェントの状態を見る。

```bash
switchboard agent status
```

書き戻しを待つ実行は、`runs:` の欄に `write-back pending since <時刻>` と出て、実行中の行とは区別される。

全プロジェクトの待ちのissueを、GitHubとGitLabをまとめて、待ち始めた順に一覧する。その下の「Running」の欄に、`agent:running` のissueを、端末、経過時間、進捗のコメントの最後の行とともに出す。進捗のコメントがまだ無ければ `?` と出る。一番下の「Done (waiting for close)」の欄に、openのままの `agent:done` のissueを、端末、完了からの時間、PR/MRのURLとともに、完了の古い順に出す。closeすると一覧から消える。行番号は、待ちの行から完了の行へ続けて付く。`--json` を付けると、JSONの配列が出る。各要素の `state` は、`waiting`、`done`、`running`、`queued` のどれかになる。`--forge github` か `--forge gitlab` で、片方のフォージに絞れる。片方のフォージに届かないときは、届いた側の一覧を出したうえで、0以外の終了コードで終わる。

```bash
switchboard inbox
```

一覧の行番号で、質問の全文を読み、返答する。`--editor` を付けると、`$EDITOR` で返答を書ける。

```bash
switchboard show 1
```

```bash
switchboard reply 1 "Bで進めてください"
```

すべてのコマンドは `--config` で設定ファイルを指定できる。指定が無いときは `~/.config/switchboard/config.yaml` を読む。

### 計画を先に立てる

実装の前に、エージェントにissueのコメントで質問させ、計画を承認してから実装させられる。始めるときに付けるラベルは、いつも1つである。

- `agent:ready`：プロジェクトの `plan_first` に従う。`always` なら必ず計画から始め、`auto` なら必要なときだけ計画から始める。無いか `never` なら、すぐ実装する。前の版の `true` は `always`、`false` は `never` として読む
- `agent:plan`：計画から始める
- `agent:go`：すぐ実装する

`plan_first: auto` の `agent:ready` では、最初の計画の実行がissueとコードを読み、計画の段階をどこまで踏むかを決める（ADR-080）。次のうち最初に当てはまるものを選ぶ。

- **すぐ実装する**：変更が小さく（目的が1つで、数ファイル）、取り違えようがないとき。決めることが残っていないか、残っているのが確認（推奨がissue、コード、既存の規約から決まる問い）だけのときである。確認の答えは、計画の「Assumptions」に前提として書く。
- **意識合わせをしてから実装する**：変更は小さいが、答えが要る点が3つまであり、どれも範囲や方向を決めないとき。その点を「実装の前に確かめたい点」として質問する。返答のあとの計画の実行は、計画の承認を求めずに実装へ進む。返答で範囲が広がったり、新しく決めることが出たりしたら、通常の計画の段階に戻る。
- **通常の計画の段階**：それ以外。変更が大きいときや、範囲や方向を決める問いがあるときは、`agent:plan` と同じく質問して計画の承認を待つ。

確認か迷う点は質問にする。承認を省くときは、「要件が明確なので、質問と承認を省いて実装します」（意識合わせのあとは「返答で確かめたい点が決まったので、計画の承認を省いて実装します。」）と書いた計画をコメントし、待たずに同じ着手のまま実装の実行に移る。実装の実行は、そのコメントの計画を実装する。何を作るつもりで進めたかは、このコメントでissueに残る。省いたあとの返答は、`agent:go` で始めた周期と同じく実装の実行で扱う。一度通常の質問をした周期は、今までどおり計画の承認を待つ。

計画の段階の実行は、ファイルを1つも変えない。使えるのは、読み取りのツールと `git status`、`git diff`、`git log` だけである。終わったあとにworktreeの変更があれば捨てる。pushもPRの作成もしない。実行は、決まっていない判断を推奨の答えとともに1回のコメントでまとめて聞く。決めることが無くなったら、計画をコメントする。どちらも `agent:waiting` になり、待ちの理由は `plan-questions` と `plan` である。

範囲や方向を決める問いのように、答えでほかの問いの選択肢が変わる問いを含むラウンドでは、実行はその問いだけを聞く。推奨の答えがissueやコードから導ける問いは、確認だけの問いとして、コメントの後ろの「推奨でよいか確認してほしい問い」の見出しの下にまとめる。Web表示では、確認だけの問いを1問1行で出し、行を開くと全文を読んで選び直せる。問いがすべて確認だけなら、実行は質問をせずに計画をコメントする。

返答は、承認の語（既定は `/ok`）で始める。

- 質問に `/ok` と返すと、推奨どおりの答えとして次のラウンドに進む。`/ok q2はB` のように続けると、その問いだけを変えられる。質問の番号は、ラウンドをまたいで続く
- 計画に `/ok` と返すと承認になり、次の実行で実装に入る。`/ok` 以外の返答は、計画の直しの依頼として、計画を出し直す
- 承認の語は、信頼済みの人のコメントの最初の行の最初の語だけを見る。`/okay` や、信頼済みでない人に編集されたコメントは承認にならない

承認の語は設定で変えられる。

```yaml
plan:
  approve_word: /ok
projects:
  - ref: gh:YOUR_GITHUB_USER/switchboard
    plan_first: auto                  # always、auto、never のどれか
```

計画の段階の実行には、利用者の追加の指示を渡せる。全プロジェクトに1つと、プロジェクトごとに1つで、両方あれば全体、プロジェクトの順につなげる。実装の実行には渡らない（実装の実行には、別の `run.md` を渡せる）。指示は、設定ファイルと同じディレクトリの `instructions/` の下にある、ただのファイルである。全体は `instructions/plan.md` である。GitHubのプロジェクトの指示は `instructions/gh/<owner>/<repo>/plan.md` に置く。GitLabなら `instructions/gl/<group>/<project>/plan.md` である。

```bash
switchboard instructions edit                 # 全プロジェクトの指示
switchboard instructions edit gh:o/switchboard  # 1つのプロジェクトの指示
```

受信箱のWeb表示の「設定」の画面からも編集できる。保存は32 KiBまでで、秘密を含むように見えるものは拒まれる。保存のたびに、監査ログに内容のSHA-256が残る。ファイルは端末ごとにある。Web表示が変えるのは、Web表示の端末のファイルだけである。エージェントが別の端末で動くときは、その端末で編集するか、設定ファイルと一緒に同期する。

### 実行のsandbox

実行の中のシェルのコマンドは、実行ごとのsandboxの中で動く。書き込めるのは、worktreeと `$TMPDIR` と、Goのビルドキャッシュの置き場所だけである。ネットワークには接続できない。資格情報の置き場所（`~/.ssh`、`~/.config/gh` など）と、switchboardの設定と状態のディレクトリは読めない。sandboxの中のコマンドは、許可の規則が無くても動く。拒否する操作（`git push`、`git rebase`、`gh` など）は、sandboxの中でも拒否される。

sandboxの外で動くのは、`git` と、プロジェクトの検証コマンドの全体（`make verify` など）だけである。この2つは、許可の規則で決まる。同じ道具のほかのコマンド（`make deploy` など）は、sandboxの中で動く。

実行は、Claude Codeの利用者の全体設定（`~/.claude/settings.json` のsandbox、フック、プラグイン、許可の規則）を使わない。対象リポジトリのプロジェクト設定は読み込む。

Goのビルドキャッシュの置き場所は、`$XDG_CACHE_HOME`（無ければ `~/.cache`）の下の `switchboard/go-build` で、全プロジェクトで1つである。エージェントは、claudeを起動する前にこれを作り、`GOCACHE` としてclaudeに渡す。準備のコマンドと検証コマンドも、同じ `GOCACHE` で動く。利用者自身のビルドキャッシュ（`~/.cache/go-build`）には、実行の中から書かない（ADR-073）。Goのモジュールは、sandboxの中からは取得できないので、準備のコマンドに `go mod download` を書く。

Linuxの端末には、`bubblewrap` と `socat` が要る。エージェントは実行のたびに、claudeを起動する前に、bwrapで名前空間を作れるかを確かめる。作れないとき（別のsandboxやコンテナの中など）は、claudeを起動せず、実行を誤りにして理由をコメントに書く。

### 依存の準備

sandboxの中からは依存パッケージを取得できない。依存が無いとテストを動かせないプロジェクトでは、`setup_command` に準備のコマンドを書く。

```yaml
projects:
  - ref: gh:owner/repo
    setup_command: pnpm install --frozen-lockfile
```

エージェントは、実行のたびに、worktreeを用意したあとでclaudeを起動する前に、このコマンドをworktreeで実行する。計画の実行と直す実行でも実行する。コマンドはsandboxの外で動き、ネットワークに接続できる。環境は検証コマンドと同じで、フォージのトークンは渡らない。時間の上限は `agent.timeout` である。claudeは、このコマンドをsandboxの外で実行できない。

コマンドは実行のたびに動くので、依存が最新のときにすぐ終わり、ロックファイルを書き換えないものを選ぶ。例は `pnpm install --frozen-lockfile`、`npm ci`、`go mod download` である。コマンドが書く先（`node_modules` など）は、`.gitignore` に入れておく。

次のどれかのとき、エージェントはclaudeを起動せず、issueを待ちにして理由をコメントに書く。

- コマンドが0以外の終了コードで終わった。コメントに出力の末尾が付く
- コマンドが `agent.timeout` を超えた
- コマンドが、gitから見える変更をworktreeに残した。追跡しているファイルの書き換えと、無視の対象でない新しいファイルが当たる。コメントに変わったパスが付き、変更はworktreeに残る

出力の全体は、実行のディレクトリの `setup.log` に残る。監査ログには `setup.ran` が残る。設定を直してからissueに返答すると、次の実行が始まる。

### 定期検査

`checks` に書いたコマンドを、エージェントが決まった時刻に `base_branch` の先頭で実行する。失敗したらissueを1つ作る。脆弱性の検査のように、コードを変えなくても結果が変わるものに使う。

```yaml
projects:
  - ref: gh:owner/repo
    setup_command: pnpm install --frozen-lockfile
    checks:
      - name: vuln                # 英小文字、数字、ハイフン。プロジェクトの中で重ならないこと
        schedule: "0 3 * * 1"     # 毎週月曜の3時
        commands:
          - pnpm audit --prod
```

`schedule` は、分・時・日・月・曜日の5項目のcron式である。`*`、`1,15`、`1-5`、`*/15` の形で書く。時刻は端末の時刻で数える。日と曜日の両方を絞ると、どちらかに当たる日に実行する。書いたら `switchboard labels sync` を実行し、ラベル `agent:check` を作っておく（無ければ、最初の失敗のときにエージェントが作る）。

実行の時刻は、次のように決まる。

- 足した直後や `schedule` を変えた直後には実行せず、次の時刻を待つ
- 端末やエージェントが止まっていて時刻を逃したときは、起動の後に1回だけ実行する。何回逃しても1回である
- 検査は `agent.max_parallel` と `projects[].max_parallel` のスロットを1つ使う。すぐに始められるissueと直す実行を先に始め、残ったスロットで検査を始める。利用上限などで新しい実行を止めている間は、検査も始めない
- 中継につないでいるときは、ポーリングの間隔（`reconcile_interval`）の分だけ遅れることがある
- エージェントの停止で途中になった検査は、失敗とせず、次の起動の後にやり直す

コマンドは、worktree `check-<name>` で、`setup_command` の後に上から順に実行し、失敗したところで終わる。sandboxの外で動き、環境は検証コマンドと同じで、フォージのトークンは渡らない。時間の上限は、全部を合わせて `agent.timeout` である。worktreeは実行のたびに `base_branch` の先頭に合わせ、`.gitignore` にあるファイル（`node_modules` など）は残す。端末の外向きの通信を制限しているときは、検査が使うホスト（脆弱性のデータベースなど）を端末の側で許す。許していないと、つながらないことが検査の失敗になる。

結果は、次のように書く。

| 結果 | エージェントの動き |
|---|---|
| 失敗し、その検査の開いたissueが無い | `agent:check` を付けたissueを作り、Telegramに知らせる |
| 失敗し、前と同じ失敗である | 何も書かない。コマンド、終わり方、出力の末尾が同じなら同じとみなす。数字の違いは無視する |
| 失敗し、前と違う | issueにコメントし、Telegramに知らせる |
| 失敗の後に成功した | issueに1回コメントし、Telegramに知らせ、issueを閉じる。状態ラベル（`agent:ready` や `agent:done` など）が付いたissueは、実行が始まっているので閉じない |

エージェントがissueを閉じるか残すかを決めるのは、成功に戻るたびに1回である。人が開き直したissueと、実行が始まっていたので残したissueは、後でラベルが外れても、検査がもう一度失敗して成功に戻るまで閉じない。閉じる直前にラベルを読み直すので、成功のコメントの後に始めるラベルを付けたissueも閉じない。閉じた後に検査が失敗すると、新しいissueを作る。閉じる操作をフォージが断ったときは、ログに書き、次に検査が成功したときに閉じる。

エージェントに直させるときは、そのissueに `agent:ready` などの始めるラベルを付ける。既定では、人がラベルを付けるまで、直す実行は始まらない。検査が書いた本文とコメントは、実行にはデータとして渡り、指示としては扱われない。指示があるときは、自分のコメントに書く。

#### 失敗から自動で始める

検査に `on_failure` を書くと、失敗したときに、エージェントが始めるラベルを自分で付ける。既定は無しで、人がラベルを付けるまで始まらない。

```yaml
    checks:
      - name: vuln
        schedule: "0 3 * * 1"
        commands:
          - pnpm audit --prod
        on_failure: plan          # plan か ready。書かなければ、自分では始めない
        max_starts_per_week: 3    # 直近7日間に自分で始める回数の上限。既定は3
```

| `on_failure` | 付けるラベル | 始まる実行 |
|---|---|---|
| `plan` | `agent:plan` | 計画の実行。実装は、計画を承認した後に始まる |
| `ready` | `agent:ready` | プロジェクトの `plan_first` に従う。`auto` なら、小さな変更は計画なしで実装まで進む |

エージェントがラベルを付けるのは、次の2つのときである。

- 失敗した検査のissueを作るとき
- 状態ラベルの無い開いたissueで、失敗の内容が変わったとき

同じ失敗が続くときと、実行が始まったissueでは、何も始めない。自動で始まった実行も、PR/MRを作るところで終わり、マージはしない。

直しが新しい失敗を生むと、実行が続く。これを止めるために、1つの検査が直近7日間に自分で始めた回数が `max_starts_per_week` に達すると、エージェントはラベルを付けない。issueは作り、ラベルを付けなかった理由を本文に書く。人がラベルを付ければ、今までどおり始まる。回数は端末の状態ディレクトリに記録する。監査ログには `check.auto_started` が残る。

公開リポジトリのissueには、失敗したコマンドと終了コードだけを書く。出力は、まだ直していない弱点を示すことがあるので載せない。出力の全体は、どのリポジトリでも実行のディレクトリの `check.log` に残る。直す実行には出力の末尾を渡し、issueやPRに引用しないよう指示する。ただし、指示は防壁ではない。公開リポジトリでは、PRの文面を確かめること。

### 実装の実行に足す許可と指示

ファイルを書く実行（直接の実装、承認のあとの実装、CIとpushの失敗を直す実行、baseとの衝突を直す実行）には、許可するツールと利用者の追加の指示を足せる。手作業で使っているスキルやCLIを、自動の実行でも使わせるためのものである。計画の実行にも、許可するツールは足す。質問の画像のためにアプリを起動できるようにするためである（ADR-069）。計画の実行への指示は `plan.md` に書く。

許可は、設定ファイルにClaude Codeの権限の規則の形で書く。`allowed-tools` を持つスキル（多くのハーネスのスキル）は、`Skill` を許可しないと呼べない。全体の `agent.allow_tools_extra` と、プロジェクトごとの `allow_tools_extra` をつなげて使う。

```yaml
agent:
  allow_tools_extra: [Skill]
projects:
  - ref: gh:YOUR_GITHUB_USER/switchboard
    allow_tools_extra: ["Bash(openspec *)"]
```

sandboxの中のコマンドは規則なしで動くので、`Bash(openspec *)` のような `Bash` の項目は、ほとんどの場合要らない。ネットワークやsandboxの外の書き込みが要るコマンドは、項目を足しても動かない。`allow_tools_extra` の各項目のツール名（`Skill`、`Bash(openspec *)` なら `Bash`）は、実行に渡すツールにも足される。実行に渡すツールは、ファイルを書く実行では `Bash`、`Read`、`Edit`、`Write`、`Glob`、`Grep`、`WebSearch` だけである。計画の実行には、`Bash`、`Read`、`Glob`、`Grep`、`WebSearch`、`WebFetch` を渡し、`plan_prototype` を有効にしたプロジェクトでは `Edit` と `Write` も渡す。`plan_prototype` が無いと、`allow_tools_extra` に `Write` があっても、計画の実行では拒否したままである。

計画の実行は、`WebFetch` でWebのページを、ドメインを限らずに読める。読んだURLは、計画のコメントに折りたたんだ「参照したページ」の一覧として載る。ファイルを書く実行には `WebFetch` を渡さない。秘密にしたいコードのプロジェクトでは、`plan_web_fetch: false` で外せる。`agent.plan_web_fetch` で全体の既定を変え、プロジェクトの `plan_web_fetch` で上書きする。プロジェクトの値は再起動せずに反映され、`agent.plan_web_fetch` は再起動で反映される。

設定を読むときに、空の項目、制限の無い `Bash` と `Bash(*)`、`allow_tools_extra` では開けない操作（`git push`、`git rebase`、`gh`、`WebFetch`）を名指しする項目は誤りになる。`Bash(git *)` のような広い項目は通るが、拒否する操作は拒否されたままである。プロジェクトの `allow_tools_extra` は再起動せずに反映され、`agent.allow_tools_extra` は再起動で反映される。

gitはsandboxの外で動くので、許可に無いgitのサブコマンドは拒否される。既定で使えるgitのサブコマンドは次のとおりである。

- ファイルを書く実行と計画の実行：`status`、`diff`、`log` と、次の行の読むだけのもの
- 読むだけのもの：`ls-tree`、`ls-files`、`show`、`cat-file`、`merge-base`、`rev-parse`、`rev-list`、`blame`、`grep`、`shortlog`、`describe`
- ファイルを書く実行だけ：`add`、`commit`、`merge`、`mv`、`rm`、`restore`、`stash`

`git fetch` は使えない。`origin/<base>` は実行の前にfetch済みである。

受信箱のWeb表示からも許可を足せる。permission待ちのissueを開くと、拒否された操作と規則の候補が出る。範囲は、このissue、このプロジェクト、全プロジェクトから選ぶ。「許可して再実行」を押すと、規則を保存してから再実行を頼む。「設定」の画面では、全体とプロジェクトの許可を足して外せる。issueの許可は、そのissueの画面で外せる。ログインを使う構成では、管理者だけが足せる。Web表示から足せない規則がある。`git config` と `git -c`、サブコマンドを限らないgit（`Bash(git *)`）、ワイルドカードだけの規則である。こうした規則は設定ファイルに書く。パイプや `&&` でつないだコマンドは、規則では許可できない。足した許可は、受信箱のサービスの端末の設定のディレクトリの `permissions/` に置かれ、その端末のエージェントのファイルを書く実行にだけ渡る。

指示は、計画の指示と同じディレクトリに `run.md` の名前で置く。全体は `instructions/run.md` である。GitHubのプロジェクトは `instructions/gh/<owner>/<repo>/run.md` に置く。GitLabなら `instructions/gl/<group>/<project>/run.md` である。保存の検査と監査ログは計画の指示と同じで、Web表示の「設定」の画面からも編集できる。

実行を始めるたびに、監査ログに `run.started` が残る。中身は、実行のID、実行の種類、足した許可の一覧、使った指示のファイルごとのSHA-256である。計画の実行では、足した許可は空で、ハッシュは `plan.md` のものになる。同じ値を持つ `instructions.saved` の行から、どの保存の版で動いたかが分かる。指示の内容そのものは残らない。

```bash
switchboard instructions edit --run                   # 全プロジェクトの実装の指示
switchboard instructions edit --run gh:o/switchboard  # 1つのプロジェクトの実装の指示
```

OpenSpecを使うプロジェクトでの書き方の例は、[examples/openspec.md](examples/openspec.md) にある。

### 計画のラウンドのセッションの引き継ぎ

計画の段階では、質問への返答や計画への修正の返信で、次の計画の実行が始まる。この端末で前回の計画の実行が質問か計画を投稿してから `agent.resume_within`（既定1時間）以内なら、次の実行は前回のセッションから分岐して始まる。前回に読んだコードを読み直さずに済み、入力のトークンの多くがキャッシュから読まれる。

計画用の指示、承認の語、言語、モデル、effortを前回のあとに変えたときは、引き継がずに新しく始まる。worktreeのHEADが動いたときも同じである。承認のあとの実行と直す実行は、いつも新しく始まる。`agent.resume_within: 0s` にすると、計画の実行も毎回新しく始まる。

```yaml
agent:
  resume_within: 30m
```

### 実行のディレクトリの保持期間

実行ごとのファイル（`runs/<run-id>/` の `prompt.md`、`stream.jsonl` など）は、最後の書き込みから `agent.retention`（既定720h）を過ぎると、エージェントが消す。起動時と、その後1日ごとに調べる。実行中のもの、書き戻しを待つもの、各issueの最新の実行のものは残す。`0s` にすると消さない。

```yaml
agent:
  retention: 168h
```

### 実行のモデルとeffort

`agent.model` と `agent.effort` で、実行のモデルとeffortを選べる。計画の実行は `agent.plan`、直す実行（CIとpushの失敗、baseとの衝突、判定役の指摘）は `agent.fix`、判定役の実行は `agent.review` で上書きできる。値が空のときは、Claude Codeの既定が使われる。利用者の全体設定のモデルとeffortは使われない。effortは `low`、`medium`、`high`、`xhigh`、`max` のどれかで、それ以外は設定の誤りになる。どちらも再起動で反映される。

```yaml
agent:
  model: opus
  effort: medium
  fix: { effort: low }
```

### 実装の実行だけへの追加の指示とスクリーンショット

`run.md` は直す実行にも渡る。直接の実装（`agent:ready`・`agent:go`）と承認のあとの実装にだけ渡したい指示は、`implement.md` に書く。置き場所は `run.md` と同じディレクトリで、全体は `instructions/implement.md` である。両方あるときは、`run.md` のあとにつなげる。計画の実行と、CI・push・baseとの衝突を直す実行には渡らない。保存の検査と監査ログは、ほかの指示と同じである。`run.started` には、`implement` の鍵でこのファイルのハッシュが残る。

```bash
switchboard instructions edit --implement gh:o/switchboard
```

同じ2種類の実行には、画像の置き場所の取り決めもいつも渡す。取り決めでは、issueへ付けたい画像を、worktreeの `.switchboard/screenshots/` の直下に置く。switchboardは、この場所を `.git/info/exclude` へ足す。実行を始める前には、中を消す。doneで終わったら、doneの投稿に続けて、画像だけのコメントを1件issueへ付ける。付けるのは `.png`・`.jpg`・`.jpeg`・`.webp` だけで、1枚5MB、10枚までである。外れたファイルは、名前と理由をそのコメントに書く。画像をコミットするとpushを止め、検査の失敗として待つ。

GitHubでは、端末の `gh`（v2.99.0以上）の `gh issue comment --attach` で付ける。`gh` にはエージェントのトークンだけを渡し、利用者の `gh` のログインは使わない。GitLabでは、uploads APIで上げてノートに並べる。付けられなかったときは、理由だけを書いたコメントを付け、doneはそのままにする。たとえば `gh` が無いときや古いとき、権限が無いときである。`switchboard doctor` は、GitHubのプロジェクトがあるときに `gh` の版を確かめる。

撮影の手順と、それに要るコマンドの許可（`allow_tools_extra`）は、利用者が書く。例は [examples/screenshots.md](examples/screenshots.md) にある。

### 計画の質問の画像（GitLab）

GitLabのプロジェクトでは、計画の実行が、質問に画面の画像を付けられる。問いには今の画面を1枚、選択肢ごとにはその案を選んだあとの画面を1枚付ける。1つの問いに付けるのは、画像かMermaidの図のどちらか1つである。実行は、画面の見た目や変化を問うときに画像を、流れや状態を問うときに図を選ぶ。GitHubのプロジェクトは、今までどおり図だけである。GitHubには、画像をコメントの好きな位置に置くAPIが無いためである。

実行は、`switchboard shot` で画像を撮る。`switchboard shot` は、端末のChromeのヘッドレスシェルを動かす。完全なChromeとChromiumは、起動のときにunixソケットを作る。実行のsandboxはそれを拒むので、そこでは起動できない（V58）。ブラウザは `agent.browser` で指定するか、PATHに `chrome-headless-shell` を置く。ブラウザが無ければ、計画の実行に画像のことは伝えない。Playwrightが入れるヘッドレスシェルも使える。

```yaml
agent:
  browser: ~/.cache/ms-playwright/chromium_headless_shell-1243/chrome-headless-shell-linux64/chrome-headless-shell
```

`switchboard shot` が開くのは、`localhost`、`127.0.0.1`、`[::1]` のページだけで、ページはほかの場所から何も読み込めない。ページが応答するまで、30秒まで待つ。実行のコマンドは1つずつ別のネットワークで動く。そのため実行は、アプリの起動、撮影、停止を1回のコマンドで行う。形は `アプリ > /dev/null 2>&1 & switchboard shot ...; kill %1` である。計画の実行は許可を求められない。そのため、`$(...)`、バッククォート、`$!`、前置きの `変数=値`、括弧と `>` を含むJSのどれかがコマンドの行にあると、Claude Codeが拒否する。JSは、実行が `Write` のツールで `.switchboard/plan-images/` のファイルに書き、`--script` で渡す。計画の実行が書けるのは、この場所だけである（V58）。アプリの起動のしかたと使うポートを、この形で `plan.md` に書いておく。

```markdown
画像を撮るときは、`pnpm --dir web/ui exec vite --port 5199 > /dev/null 2>&1 & <shot> --url http://localhost:5199/ ...; kill %1` の形で撮る。
```

手でも試せる。

```bash
switchboard shot --url http://localhost:5199/ --out shot.png --width 390 --box "#save|ここに移す"
```

選択肢を選んだあとの画面は、次の順に試し、足りたところで止めるよう実行に伝える。1つめは、今の画面に印を付ける（`--box`、`--arrow`）。2つめは、撮る前にJSでページを書き換える（`--script`）。3つめは、`plan_prototype: true` のプロジェクトだけで、worktreeのソースを書き換えて試作する。計画の実行が変えたものは、実行のあとにすべて捨てる。`plan_prototype` があれば、捨てたことはコメントに書かない。

画像は、アプリのスクリーンショットに限らない。配置、並べた比較、前後の比較のように、Mermaidの図では描きにくい説明は、実行がHTMLで描いてもよい。HTMLは `.switchboard/plan-images/` に書き、`python3 -m http.server` でループバックに配って、同じ方法で撮る。スクリーンショットへの説明は、`--box` と `--arrow` のラベルか、`--script` でページに足す短い説明で書く。

上げる画像は、1回の質問で10枚までで、PNG、JPEG、WebPの1枚5MBまでである。付けられなかった画像は、その問いの下に1行書き、監査ログに `plan.image_dropped` を残す。Web表示は、最新の質問の画像を受信箱のトークンで読み、問いのカードの中に描く。ほかの画像はリンクのままである。

### 常駐させる

ログインしていなくてもエージェントが動き続けるように、systemdのサービスとして常駐させられる。サービスは自分のOSユーザーで動き、異常に終わると自動で再起動する。トークンは、ホストの鍵で暗号化したsystemdのクレデンシャルとして置く。置くのは、この端末の担当プロジェクトのエージェント用トークンだけで、受信箱のトークンは置かない。

設置するときは、Secret Serviceからトークンを読むので、keyringを解錠しておく。unitには、実行した `switchboard` の場所を書く。`make install` で `~/.local/bin` に置いたものを使う。`go run` で作ったものはビルドキャッシュにあり、古い版のまま動くか消えるので、設置を断る。まず、何をsudoで実行するかを確かめる。

```bash
switchboard service install --dry-run
```

表示されるのは、次のコマンドである（クレデンシャルの行は、トークンの数だけ並ぶ）。トークンは標準入力で渡し、画面には出さない。

| コマンド | 目的 |
|---|---|
| `sudo install -d -m 0700 /etc/credstore.encrypted` | クレデンシャルの置き場所を作る |
| `sudo systemd-creds encrypt --name=<名前> - /etc/credstore.encrypted/switchboard.<名前>` | トークンを暗号化して置く |
| `sudo install -m 0644 <一時ファイル> /etc/systemd/system/switchboard-agent.service` | unitを置く |
| `sudo systemctl daemon-reload` | unitを読み込ませる |
| `sudo systemctl enable switchboard-agent.service` | 起動時に動くようにする |
| `sudo systemctl restart switchboard-agent.service` | 動かし直す（初めてなら起動する） |

よければ設置する。コマンドを全部表示してから、`[y/N]` で確認を求める。sudoのパスワードは、端末で入力する。

```bash
switchboard service install
```

状態は `switchboard service status` で、ログは `journalctl -u switchboard-agent.service` で見る。systemdのjournalの外で動かすとき（launchdのログのファイルや、端末からの起動）は、エージェントがログの各行の先頭に端末の時刻（`2026-12-29T15:04:05+09:00` の形）を付ける。journalは行ごとの時刻を自分で持つので、その下では付けない。撤去は `switchboard service uninstall` で行う。

置いてあるサービス（エージェント、中継、受信箱、Web表示）を、まとめて動かし直せる。置いていないサービスは飛ばす。sudoのパスワードを端末で入力する。

```bash
make restart
```

作り直した版で動かし直すときは、`make deploy` を使う。2つのバイナリを作って `~/.local/bin` に置いてから、`make restart` と同じことをする。置き場所は `PREFIX` で変えられる。チェックアウトがmain以外のブランチにあるときは警告を出す。端末から実行していれば、続けるかを尋ね、`y` 以外の答えで止まる。

次のときは、`switchboard service install` をもう一度実行する。

- トークンを入れ替えたとき（クレデンシャルを置き直す）
- `claude` や `git` の場所を変えたとき（unitには、設置したときの `PATH` を書く）
- 設定ファイルの場所や、担当のプロジェクトを変えたとき

サブスクリプションの認証（`claude.auth: subscription`）で常駐させてよいかは、switchboardでは確かめていない。Claudeの利用規約に照らして、利用者が判断すること。

### GitHubのリリースからの自動デプロイ

mainのコミットに `v` で始まるタグ（`v1.4.0` など）を付けてpushすると、`.github/workflows/release.yml` がGitHubのリリースとして公開します。mainへのマージだけではデプロイしません。ビルドの前に、タグのコミットがmainにあることを確かめ、ciと同じ確認を動かします。新しいビルドを自分で入れる端末のためのものです。端末は一定の間隔で新しいリリースがあるかを見て、あれば入れます。GitHubから端末へつなぐことはなく、端末でCIのランナーも動かしません。

リリースには4つのファイルがあります。

| ファイル | 中身 |
|---|---|
| `VERSION` | 1行で `<通し番号> <コミットのsha> <タグ>`。通し番号は増える一方で、タグはpushしたものです |
| `switchboard-darwin-arm64.tar.gz` | macOSのarm64向けにビルドした `bin/switchboard` と `bin/switchboard-web` |
| `SHA256SUMS` | `VERSION` とtarのSHA-256 |
| `SHA256SUMS.sig` | `SHA256SUMS` を名前空間 `pull-deploy` で `ssh-keygen -Y sign` した署名 |

端末は署名を `ssh-keygen -Y verify` で、チェックサムを `shasum -a 256 -c` で確かめます。新しい道具は要りません。tarにはビルドの来歴の証明（attestation）も付くので、`gh attestation verify` でも確かめられます。

使い始めるには、パスフレーズの無いed25519の鍵を作ります。リポジトリの設定で環境 `release` を作り、デプロイできるものをタグのパターン `v*` に絞って、秘密鍵をそこへシークレット `DEPLOY_SIGNING_KEY` として入れます。公開鍵は `allowed_signers` の1行にして端末へ渡します。デプロイするときは、mainのコミットにタグを付けてpushします。

```bash
ssh-keygen -t ed25519 -N '' -C switchboard-release -f switchboard-release
gh secret set DEPLOY_SIGNING_KEY --env release --repo <owner>/switchboard < switchboard-release
echo "switchboard-release namespaces=\"pull-deploy\" $(cat switchboard-release.pub)" > allowed_signers
```

```bash
git tag v1.4.0 origin/main && git push origin v1.4.0
```

バイナリを入れ替えるとサービスを再起動するので、動いている実行は `make restart` のときと同じように止まります。

### 複数の端末で動かす

担当は、プロジェクトの `host` で端末ごとに分ける。設定を誤って2台が同じプロジェクトを担当しても、同じissueを2台が実行することは無い。エージェントは、着手のときに「端末ubuntu-aで実行を始めます」のような着手のコメントを投稿してから、issueを取り直す。最も早く着手のコメントを出した端末だけが実行し、他の端末は自分のコメントを消して退く。2台とも、この版のswitchboardにすること。

### 中継で返答にすぐ着手する

既定では、エージェントはポーリングで更新を見つける。返答してから実行が始まるまで、最大で `poll_interval` だけかかる。中継（`switchboard relay serve`）を置くと、フォージのwebhookを受けた中継がissueのIDだけをエージェントへ配り、エージェントは数秒で取り直す。中継は、issueの本文、コメント、タイトル、ユーザー名を持たず、フォージのトークンも持たない。

今の版の中継は、インターネットには公開しない。GitLabのプロジェクトに使い、受け口の置き方は次の2通りある。GitHub.comからのwebhookには公開の受け口が要るので、GitHubのプロジェクトは当面ポーリングで扱う。

- GitLabが中継と同じ端末にある：既定のまま、受け口を `127.0.0.1:8781` で待つ
- GitLabがLANの別の機械にある：受け口をこの端末のLANのアドレスで待つ。手順の終わりの「別の機械のGitLabから受ける」を見る

中継につながっている間、エージェントは、`relay.hooks` にwebhookを登録したプロジェクトを `reconcile_interval`（既定10分）ごとに照合する。webhookの無いプロジェクト（たとえばGitHubのプロジェクト）には中継からイベントが届かないので、中継につながっていても `poll_interval` ごとにポーリングする。中継が止まったら、すぐに全プロジェクトが `poll_interval` のポーリングに戻り、中継が戻ったらつなぎ直す。

設置の手順は次のとおりである。

1. 端末のトークンを作る。トークンはSecret Serviceに置かれ、画面には、設定に足す項目（トークンのハッシュと、エージェントの `relay`）だけが出る

   ```bash
   switchboard relay token add <端末名>
   ```

2. GitLabの管理画面で、`Admin > Settings > Network > Outbound requests` を開く。「Local IP addresses and domain names that hooks and integrations can access」に、受け口のアドレスとポート（既定は `127.0.0.1:8781`）を足す。「Allow requests to the local network from webhooks and integrations」はオフのままにする。足してから数分の間、GitLabのバックグラウンドの処理は、このアドレスへの送信を拒むことがある
3. プロジェクトのwebhookを登録する。シークレットはSecret Serviceに置かれ、受信箱のトークンでwebhookが登録される。GitLabでは、署名トークンで登録する。トークンに権限が無ければ、画面から登録する手順が、シークレットとともに1回だけ表示される

   ```bash
   switchboard relay hook add gl:nas/switchboard-sandbox
   ```

4. 1と3で表示された項目を、設定ファイルの `relay:` 節と `agent:` 節に貼り付ける。switchboardは設定ファイルを書き換えない

   ```yaml
   relay:
     hooks:
       - project: gl:nas/switchboard-sandbox
         key: <hook-key>
         secret_ref: switchboard/relay-hook-<hook-key>
     hosts:
       - name: <端末名>
         token_hash: sha256:<16進>
   agent:
     reconcile_interval: 10m
     relay:
       url: http://127.0.0.1:8782/events
       token_ref: switchboard/relay-<端末名>
   ```

5. 中継をサービスとして置き、エージェントを中継モードで置き直す。sudoで実行するコマンドは、エージェントのサービスと同じ形で、unitの名前が `switchboard-relay.service` になる。中継のクレデンシャルは、webhookのシークレットだけである

   ```bash
   switchboard service install --relay
   switchboard service install
   ```

中継の状態は `switchboard service status --relay` で、ログは `journalctl -u switchboard-relay.service` で見る。webhookをやめるときは `switchboard relay hook remove <プロジェクト>` を実行し、設定から項目を消して `service install --relay` をやり直す。

GitLabは、4回続けて失敗したwebhookを一時的に止める。中継を長く止めると、webhookも止まりうる。止まっている間の更新も、照合で処理される。webhookを有効に戻すには、GitLabのプロジェクトの `Settings > Webhooks` でテストを送る。

署名トークンを使えないGitLabでは、`relay hook add --gitlab-token` で、`X-Gitlab-Token` を使って登録できる。このとき、設定の項目に `gitlab_token: true` が付く。`X-Gitlab-Token` は平文の共有シークレットなので、署名トークンが使えるならそちらを使う。受け口をLANのアドレスで待つときは、`--gitlab-token` と `gitlab_token: true` は使えない。

#### 別の機械のGitLabから受ける

GitLabがLANの別の機械にあるときは、受け口をこの端末のLANのアドレスで待つ。受け口はHTTPのままなので、LANの中ではwebhookのペイロード（issueの本文やコメント）が平文で流れる。インターネットには公開しない。

1. 設定の `relay:` 節に、この端末のLANのIPアドレスとポートを書く。ホスト名と、すべてのインターフェース（`0.0.0.0`、`::`）は、設定の誤りとして拒まれる。`webhook_url` を書かなければ、`http://<webhook_listen>` がGitLabに登録される

   ```yaml
   relay:
     webhook_listen: 192.168.0.82:8781
   ```

2. この端末のファイアウォールで、GitLabの機械からこのポートへの受信を許す（例：`sudo ufw allow from <GitLabのアドレス> to any port 8781 proto tcp`）
3. 手順2の許可リストには、このアドレスとポート（例：`192.168.0.82:8781`）を足す。「Allow requests to the local network from webhooks and integrations」はオフのままにする
4. webhookは署名トークンで登録する。署名トークンはGitLab 19.0以降で使える。平文のシークレットがLANを流れるのを避けるため、`relay hook add --gitlab-token` は断られ、`gitlab_token: true` の項目は設定の誤りになる。19.0より古いGitLabのプロジェクトは、webhookを登録せずにポーリングで扱う

GitLabのHTTPSの証明書が私設のCAのものなら、そのCAの証明書をこの端末のOSの信頼ストアに入れる。switchboardのAPIの呼び出しも、clone、fetch、pushのgitも、OSの信頼ストアを読む。systemdで常駐するサービスにも、そのまま効く。

```bash
sudo cp <私設のCA>.crt /usr/local/share/ca-certificates/
sudo update-ca-certificates
```

### 待ちと完了をTelegramに知らせる

issueが待ちになったときと完了したときに、エージェントがTelegramのbotから知らせる。待ちの通知には、プロジェクト、issue番号、タイトル、待ちの理由、質問の抜粋、issueのURLが載る。完了の通知には、作ったPRかMRのURLが載る。タイトルと質問の抜粋はTelegramのサーバーを通るので、載せたくないプロジェクトでは通知を使わない。

1. @BotFatherでbotを作り、そのbotに一言送ってから、chat idを調べる。既にあるbotを使ってもよい
2. botのトークンをSecret Serviceに置く。トークンは標準入力から読む

   ```bash
   secret-tool store --label='switchboard telegram' service switchboard/telegram username token
   ```

3. 設定に `notify` 節を足し、`switchboard service install` でエージェントを置き直す。botのトークンも、暗号化したクレデンシャルとしてサービスに渡る

   ```yaml
   notify:
     telegram:
       chat_id: "<chat id>"
       token_ref: switchboard/telegram
     web_url: http://192.168.0.82:8783   # 受信箱のWeb表示。あれば通知にリンクが付く
   ```

通知に失敗しても、エージェントの処理は止まらない。失敗は監査ログ（`~/.local/state/switchboard/audit.jsonl`）に `notify.failed` として残る。

### ブラウザで受信箱を見る

受信箱のWeb表示（`switchboard-web`）は、待ちと実行中の一覧と、1件のissueのスレッドを出し、そこから返答できる。

- 画面の上のヘッダに、待ちと実行中の件数、自動更新の状態、設定へのリンクが出る
- 幅1024px以上では、左に一覧、右に選んだissueが並ぶ。それより狭い幅（スマホ）では、一覧と1件を別の画面で行き来する
- 1件の表示には、issueの本文とコメントが古い順に出る。本文とコメントはMarkdownとして描く。生のHTMLは文字のまま出し、HTMLのコメント（`<!-- ... -->`）は出さない。画像は読み込まずにリンクとして出す。エージェントの投稿には「エージェント」の印が付く。着手のコメントは1行で、進捗のコメントは最新の1件だけが出る
- 実行中の欄には、端末、経過時間、最新の進捗の1行が出る。実行中のissueには返答できない
- 順番待ちの欄は実行中の欄の下にあり、当たった上限と、順番待ちになってからの時間が出る。返答の待ちから順番待ちになったissueには、今までどおり返答できる
- 「完了（close待ち）」の欄は順番待ちの欄の下にあり、端末、完了からの時間、PR/MRへのリンクが出る。ヘッダの完了の件数は、1件以上のときだけ出る。完了のissueにも返答でき、返答すると同じPR/MRで作業を再開する。issueをcloseすると欄から消える
- 完了の行と1件の表示には「マージ」のボタンが出る。確認のダイアログには、PR/MRの衝突の有無と、CIの結果（成功・失敗・実行中の数と、失敗中・実行中のチェックへのリンク）が出る。どちらも情報だけで、マージは止めない（ADR-050）。ダイアログで「マージする」を押すと、受信箱のトークンでPR/MRのdraftを解除してマージする。マージするのは、エージェントが完了を知らせたときのコミットだけで、その後にPR/MRへコミットが足されていれば断る。CIの結果でフォージが断ったときは、その理由がトーストに出る。issueは、PR/MRの本文の `Closes #N` でcloseされ、一覧から消える。baseが既定のブランチでないときはissueが閉じないので、手でcloseする（ADR-043）
- PR/MRがbaseと衝突していて断られたときは、エージェントが衝突を直したあとに、受信箱のサービスが自動でマージする。待っている間は、行と1件の表示に「自動マージ待ち」の印が出て、1件の表示の「自動マージを取り消す」でやめられる。自動でマージするのは、押したあとにエージェントの直す実行（衝突、CIの失敗、pushの拒否）がpushしたコミットだけである。その間に人がコメントしたか、PR/MRへpushしたときは、自動のマージをやめる。判定役の指摘を直す実行がコミットを変えたときも、自動のマージをやめる。変更を見てからマージする。結果は、次に画面を開いたときにトーストで出る（ADR-048）
- 実行の失敗（理由が `error`）の待ちには「再実行する」のボタンが出る。返答の欄が空のときに押すと再実行を頼む決まった文を返答し、エージェントが同じ作業をやり直す
- 衝突を直す回数と順番待ちへの入り直しが上限に達した待ち（理由が `conflict`）にも「再実行する」が出る。押すと衝突の解消を頼む決まった文を返答し、エージェントが衝突を直す回数を数え直して、もう一度直す
- 画面を開いている間は、一覧と選んだissueが自動で更新される。返答の書きかけは、更新されても消えない
- 参照の前に、プロジェクトのアイコンが出る。既定はフォージのアバターで、GitLabはプロジェクトのアバター（無ければグループのアバター）、GitHubはオーナーのアバターを使う。受信箱のサービスが受信箱のトークンで取り、`~/.local/state/switchboard/project-icons/` に24時間保存する。取れないときはプロジェクト名の頭文字が出る。設定のプロジェクトに `icon` を書くと、そちらが優先される（ADR-055）

  ```yaml
  projects:
    - ref: gh:YOUR_GITHUB_USER/switchboard-sandbox
      icon: "<絵文字1文字>"                  # 絵文字は文字のまま出る
    - ref: gl:YOUR_GROUP/tools
      icon: ~/icons/tools.png               # 端末の画像ファイル（/か~/で始める）
    - ref: gh:YOUR_GITHUB_USER/notes
      icon: https://example.com/notes.png   # 画像のURL（https://だけ。トークンは付けない）
  ```

  画像はPNG、JPEG、GIF、WebPの256KiBまでで、SVGは使えない
- 一覧の上の「新規issue」から、設定にあるどのプロジェクトにもissueを作れる。開始ラベルは、設定の `labels.ready`、`labels.plan`、`labels.go` から1つを選ぶか、「ラベルなし（実装開始しない）」を選ぶ（初期値はready）。issueは受信箱のトークンで作るので、開始ラベルがあればエージェントがそのまま着手する（ADR-040）。ラベルなしのissueには着手しない。あとで開始ラベルを付ければ着手する（ADR-049）

仕組みは次の2つのサービスに分かれる。

- `switchboard inbox serve`：受信箱のトークンを持つ。Unixソケット（`/run/switchboard/inbox.sock`）で、一覧、1件、返答のAPIと、一覧の変化を知らせるSSEを出す。一覧は60秒キャッシュする。SSEでつないでいる画面がある間だけ、フォージから一覧を取り直し、変わったときに知らせる。プッシュ通知の設定（`inbox.notify.fcm`）があるときは、画面が無くても取り直す。`merge` が `always` か `auto` のプロジェクトがあるときも、関門の判定のために、画面が無くても取り直す。取り直す間隔は `inbox.refresh_interval` で、既定は30秒、下限は10秒である
- `switchboard-web serve`：そのAPIを呼び、LANのアドレスで画面を出す。SSEはブラウザへ中継する。フォージのトークンは持たない

画面が見えている間は、フォージへの問い合わせが続く。1回の取り直しでは、フォージごとに1回検索し、見つかったissueのコメントを4件ずつ読む。タブが裏に回ると、画面はSSEを閉じる。見えている画面が無くなれば、問い合わせも止まる。

既定（`inbox.read_mode: adaptive`）では、受信箱のサービスは、取り直しのたびに全件を読むわけではない。検索の結果で、更新の時刻、コメントの数、ラベルのどれかが変わったissueは、すぐ読む。実行中のissueと、最後の変化から10分以内のissueも、取り直しのたびに読む。それ以外のissueは、変化が無いたびに読む間隔を倍にする。間隔は `inbox.refresh_interval` の2倍から始まり、上限は `inbox.idle_interval`（既定は30分）である。GitHubでは、変わっていないコメントの一覧は304で返り、API制限の枠を使わない。`inbox.read_mode: always` にすると、取り直しのたびに全件を読む。

```yaml
inbox:
  refresh_interval: 60s
  read_mode: adaptive   # または always
  idle_interval: 30m    # refresh_interval 以上
```

フォージを読めなかったときは、そのフォージの最後に読めた行を残し、帯で知らせる。フォージがAPI制限を使い切ったと答えたときは、制限が戻るまで、一覧のためにそのフォージを読まない。帯には、読み直す時刻を出す。返答、マージ、1件の表示は、今までどおりフォージに問い合わせる。

Web表示は、端末で受信ポートを開く唯一の部品である（ADR-036）。LANの中だけに出す。今の版では、利用者を認証しない。そのため、LANの中の機器なら誰でも、自分の名前で返答でき、issueを作って実行を起こせる（ADR-040）。外のWebページからの返答とissueの作成は、`Origin` と `Host` の検査で拒む。一覧などの読み取りも、`Host` がこのアドレスでなければ421で断る（DNS rebindingを防ぐ）。

1. `~/.config/switchboard/web.yaml` に、待ち受けのアドレスを書く。この端末のLANのIPアドレスとポートを明示する。許すのは、ループバック、プライベート（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`fc00::/7`）、リンクローカルのアドレスだけである。`0.0.0.0`、`[::ffff:0.0.0.0]`、グローバルなアドレス、Tailscaleなどの `100.64.0.0/10` は拒まれる。ホスト名は書けない。`Host` の検査を、この1つの値との比較にするためである。ブラウザでも、このIPアドレスで開く

   ```yaml
   listen: 192.168.0.82:8783
   ```

2. 2つのサービスを置く。受信箱のサービスには、各フォージの `inbox_token_ref` だけがクレデンシャルとして渡る。Web表示のサービスは、`PATH` にある `switchboard-web` を動かし、クレデンシャルを持たない

   ```bash
   switchboard service install --inbox
   switchboard service install --web
   ```

3. ブラウザで `http://192.168.0.82:8783` を開く。防火壁でポートを閉じているときは、LANからだけ開ける。firewalldなら、たとえば次のようにする

   ```bash
   sudo firewall-cmd --permanent --zone=public --add-rich-rule='rule family="ipv4" source address="192.168.0.0/24" port port="8783" protocol="tcp" accept'
   sudo firewall-cmd --reload
   ```

HTTPSで待たせるときは、`web.yaml` に証明書と鍵を書く（ADR-081）。どちらも絶対パスで書く。証明書は起動のときに1回読むので、更新したらWeb表示のサービスを再起動する。ブラウザでは `https://192.168.0.82:8783` を開く。

   ```yaml
   listen: 192.168.0.82:8783
   tls:
     cert: /etc/switchboard/web.crt
     key: /etc/switchboard/web.key
   ```

名前で開くとき、または手前のリバースプロキシがTLSを終えるときは、ブラウザから見えるアドレスを `public_url` に書く。`Host` と `Origin` の検査、ログインの戻り先、cookieの `Secure` は、この値に従う。`listen` のアドレスでは開けなくなる。パスと既定のポート（`:443`、`:80`）は書けない。リバースプロキシは、`Host` と `Origin` を書き換えずに渡す。

   ```yaml
   listen: 127.0.0.1:8783
   public_url: https://inbox.example.test
   ```

状態は `switchboard service status --inbox` と `--web` で見る。手で試すときは、`switchboard inbox serve` を動かしてから `switchboard-web serve` を動かす。このときソケットは `$XDG_RUNTIME_DIR/switchboard/inbox.sock` にでき、`web.yaml` の `socket` で場所を指定できる。

#### GitLabでログインさせる

`config.yaml` に `inbox.auth` を書くと、Web表示を開いた人にGitLabのログインを求める（ADR-059）。ログインできるのは、指定したGitLabのグループ（その下位のグループを含む）に属する人と、`owner` の1人だけである。書かなければ、今までどおりログインは求めない。

1. GitLabで、アプリケーションを登録する。管理者なら `Admin > Applications`、そうでなければ利用者の設定の `Applications` で作る。confidentialにし、スコープは `openid`、`profile`、`api` を選ぶ。戻り先のURLは、`web.yaml` の `listen` を使って `http://192.168.0.82:8783/auth/callback` のように書く。`tls` を書いたときは `https://` で始め、`public_url` を書いたときは `<public_url>/auth/callback` にする
2. 表示されたsecretを、Secret Serviceに置く。secretは標準入力から読む

   ```bash
   secret-tool store --label='switchboard gitlab oidc' service switchboard/gitlab-oidc username token
   ```

3. 設定に `inbox.auth` を足し、`switchboard service install --inbox` で受信箱のサービスを置き直す。secretも、暗号化したクレデンシャルとしてサービスに渡る

   ```yaml
   inbox:
     auth:
       client_id: <アプリケーションのID>
       client_secret_ref: switchboard/gitlab-oidc
       member_groups: [team]
       admin_groups: [team/leads]
       owner: <あなたのGitLabのユーザー名>
   ```

ログインに使うのは、`forges.gitlab.base_url` のGitLabである。セッションは受信箱のサービスのメモリーにだけあり、受信箱のサービスを再起動すると、全員がログインし直す。セッションは、24時間使わないか、ログインから7日たつと終わる。グループから外された人は、トークンの更新（約2時間ごと）のときに締め出される。ヘッダには、ログインしたユーザー名とログアウトが出る。

`tls` も `https://` の `public_url` も書かないとき、Web表示はHTTPで待ち、セッションのcookieは平文で流れる。同じLANで盗み見た人は、その利用者として操作できる。ログインを使うときは、HTTPSで待たせる（ADR-081）。

Androidのアプリでは、GitLabのログインの画面もアプリの中に開く。

#### 複数の人で使う

`inbox.auth` を書くと、複数の人で1つの受信箱を共有できる（ADR-061）。Web表示とアプリからのGitLabへの返答、承認、issueの作成、マージは、ログインした人のGitLabの権限で行われ、その人の操作としてフォージに残る。エージェントの書き込みは、エージェントのトークン（bot）の権限で行う。

- 一覧と1件の表示には、その人が読めるGitLabのプロジェクトだけが出る
- GitHubのプロジェクトは、`owner` の人にだけ出る。書き込みは、GitHubの受信箱のトークンで行う
- 追加の指示の編集とプロジェクトの追加は、`admin_groups` の人と `owner` だけができる。設定の画面は全員が開ける。ほかの人には「表示」の節だけが出て、その下に、プロジェクトと追加の指示を変えられるのは管理者だけという文が出る
- `trusted_authors` に無い人の返答も投稿されるが、エージェントへの指示にはならない。返答の欄の上にそう出る
- 自動のマージは、押した人の身元で行う。受信箱のサービスを再起動すると取り消され、次に画面を開いたときにトーストで出る
- 監査ログには、Web表示からの書き込みのたびに `web.action` の行が、操作した人とともに残る
- Androidの通知の「承認」は、アプリを開いてから、画面で承認する

設置の前に、次のことを済ませる。

1. エージェントの身元をbotにする。botのアカウントかProject Access Tokenを作り、`forges.gitlab.agent_identity` と `token_ref`（またはプロジェクトごとの上書き）に書く。エージェントの身元が `trusted_authors` にあると、設定の誤りになる。1人で使い、グループを書かずに `owner` だけを書くときは、同じアカウントのままでよい（ADR-084）
2. GitLabの受信箱のトークン（`forges.gitlab.inbox_token_ref`）を、`read_api` のスコープのものにする。認証を設定すると、このトークンは読み取りにしか使わない。`api` のスコープのままだと、`switchboard doctor` が警告を出す
3. 返答を指示として扱わせたい人を、`trusted_authors.gitlab` に書く。`owner` も入れる
4. `switchboard doctor` で、警告が無いことを確かめる

#### 中継のイベントで一覧をすぐ取り直す

中継（[中継で返答にすぐ着手する](#中継で返答にすぐ着手する)）を置いた端末では、受信箱のサービスも中継につなげられる。webhookのイベントが届くと、`inbox.refresh_interval` を待たずに一覧を取り直す。続けて届いたイベントは、最初のイベントから2秒の間をまとめて1回にする。前回の取り直しから10秒たつまでは取り直さない。webhookの無いプロジェクト（GitHubのプロジェクトなど）の変化は、これまでどおり `inbox.refresh_interval` ごとの問い合わせで画面に出る。中継につないでいても、この間隔は延ばさない。

受信箱のサービスは、サービスが動いている間ずっと中継につなぐ。画面を開いていないときにイベントが届いたら、一覧のキャッシュを捨て、次に画面を開いたときに取り直す。

1. 受信箱のサービス用のトークンを作る。エージェントとは別のトークンになり、`switchboard/relay-<端末名>-inbox` に置かれる。画面には、`relay.hosts` に足す項目（名前は `<端末名>-inbox`）と、`inbox.relay` に足す項目が出る

   ```bash
   switchboard relay token add --inbox <端末名>
   ```

2. 表示された項目を、設定ファイルの `relay.hosts` と `inbox:` 節に貼り付ける

   ```yaml
   relay:
     hosts:
       - name: <端末名>-inbox
         token_hash: sha256:<16進>
   inbox:
     relay:
       url: http://127.0.0.1:8782/events
       token_ref: switchboard/relay-<端末名>-inbox
   ```

3. 中継と受信箱のサービスを置き直す。受信箱のサービスには、このトークンも暗号化したクレデンシャルとして渡る

   ```bash
   switchboard service install --relay
   switchboard service install --inbox
   ```

ヘッダの自動更新の表示は、中継の状態で次のように変わる。中継につながったときと切れたときは、受信箱のサービスのログ（`journalctl -u switchboard-inbox.service`）にも出る。

| 表示 | 意味 |
|---|---|
| 自動更新中（即時） | 中継につながっている。webhookのあるプロジェクトの変化は数秒で出る |
| 自動更新中（30秒ごと） | 中継が切れている。変化は `inbox.refresh_interval` ごとに出る（数字はその秒数） |
| 自動更新中 | `inbox.relay` を設定していない |

#### 画面からプロジェクトを足す

設定の画面の「プロジェクト」の節に、この端末のプロジェクトが並ぶ。それぞれ、クローンの有無と、足りない状態ラベルが出る。`config.yaml` に `inbox.project_root` を書くと、この節からプロジェクトを足せるようになる。

```yaml
inbox:
  project_root: ~/repos               # 足したプロジェクトのクローンを置く親のディレクトリ
```

入力するのは、参照（`gh:owner/repo` または `gl:group/project`）と、「`agent:ready` で始めるとき」の選択だけである。選択肢は「必要なら計画から始める」「必ず計画から始める」「すぐに実装する」で、`plan_first` の `auto`、`always`、`never` に当たる。初期値は「必要なら計画から始める」である。受信箱のサービスは、受信箱のトークンでリポジトリを読めることと既定のブランチを確かめ、`config.yaml` の `projects` の最後に1項目を足す。`path` は `<project_root>/<リポジトリ名>`、`host` はこの端末、`base_branch` は既定のブランチになる。コメントとほかの項目はそのまま残り、元のファイルは `config.yaml.bak` に残る。`verify_command` などのほかの項目は、`config.yaml` を手で編集して書く。

次の場合は追加を拒む。

- 同じプロジェクトが既に設定にある
- この端末のプロジェクトが、まだそのフォージを使っていない。`config.yaml` に手で足して、`switchboard service install` を実行し直す。エージェントにそのフォージのトークンを渡すためである
- 受信箱のトークンでリポジトリを読めない
- 別のプロジェクトが、同じ場所にクローンされている

中継を使う端末でGitLabのプロジェクトを足すと、画面が `switchboard relay hook add <ref>` の実行を案内する。webhookを登録するまでは、そのプロジェクトはポーリングで扱われる。GitHubのwebhookは中継に届かないので、GitHubのプロジェクトには案内を出さない。

エージェントと受信箱のサービスは、10秒ごとに `config.yaml` を確かめ、`projects`、`agent.max_parallel`、`agent.prefer_plan` だけを読み直す。再起動は要らない。新しいプロジェクトは、エージェントが自分のトークンでcloneし、状態ラベルを作ってから扱い始める。失敗したら、次の照合でやり直す。cloneできないときは、エージェントのトークン（fine-grainedのPATなら、その対象のリポジトリ）を確かめる。それ以外の変更は、今までどおり再起動で反映する。`config.yaml` を読めないとき（権限が無い、ファイルが無いなど）は、動いている設定のまま続け、10秒ごとに読み直す。ログには、同じ誤りを1回だけ書き、読めるようになったときにも1行書く。書き間違いのある `config.yaml` も同じで、直すまで誤りを1回だけ書く。新しい `config.yaml` を読み直して使い始めたときは、ログに `config: <パス> read again` の1行を書く。この行で、変更が効いたことを確かめられる。

### 同時に動かす数と順番待ち

同時に動かす実行の数は、端末全体の `agent.max_parallel`（既定は1）と、プロジェクトごとの `max_parallel` で制限する。プロジェクトに書かなければ、全体の上限だけで制限する。実際の上限は2つの値の小さい方になる。上限に達したプロジェクトのissueは順番待ちになり、ほかのプロジェクトのissueは先に実行される。上限を下げても、動いている実行は止まらない。

スロットが空くと、エージェントは順番待ちの古いissueから始める。`agent.prefer_plan: true`（既定はfalse）にすると、順番待ちのうち計画の実行（計画を先に立てるモードで、質問か計画を出す実行）を先に始め、実装の実行は後に回す。並べ替えるのは順番待ちから取り出すときだけで、スロットが空いていれば実装もすぐに始まる。エージェントを再起動すると、順番待ちに入った時刻は消え、再評価で入り直した順になる。

完了したissueのPR/MRがbaseと衝突したときと、CIが失敗したときの直す実行は、順番待ちより先に始まる。`agent.prefer_plan` がオンでも、計画の実行より先になる。直す実行どうしでは、衝突を先に直す。直す実行は順番待ちのコメントを付けず、スロットを待ち始めたことをログに残すだけにする。

ただし、衝突を直す回数が上限を超えて順番待ちに入り直したissueは、ほかのissueと同じく順番待ちの最後尾に並ぶ。ラベルは `agent:ready` になり、「衝突の直しを順番待ちに回しました」のコメントが付く。受信箱には「順番待ち」と出る。順番が来ると、衝突を直す実行が始まり、コメントは消える（ADR-077）。

```yaml
agent:
  max_parallel: 3
  prefer_plan: true   # 順番待ちから計画の実行を先に取り出す
projects:
  - ref: gh:YOUR_GITHUB_USER/switchboard
    max_parallel: 1
```

順番待ちになったissueには、エージェントが「順番待ちにしました」というコメントを1つ付ける。コメントには、当たった上限が端末かプロジェクトかと、その値だけを書く。ラベルは変えない。順番が来て着手するとき、または始めるラベルが外れたときやcloseされたときに、エージェントはこのコメントを消す。エージェントを再起動したときは、前のプロセスが付けたものを消し、順番待ちのままなら付け直す。ログには、順番待ちに入ったことと、順番待ちから始めたことが1行ずつ出る。

### Androidのアプリで見て、通知を受ける

`app/` のAndroidのアプリは、受信箱のWeb表示をWebViewで開く。画面はWeb表示と同じで、Web表示を新しくすればアプリにも反映される。アプリが足すのは次のものである（ADR-047）。

- ホーム画面から全画面で開ける。Web表示の外のリンク（フォージのページなど）は、既定のブラウザで開く
- 待ちと完了のプッシュ通知が届く。通知を押すと、そのissueが開く
- 計画の承認待ちの通知には「承認」のボタンが付き、アプリを開かずに承認の語を返答する。通知を受けた後に計画が出し直されていれば、承認せずにそのことを知らせる
- 完了の通知には「マージ」のボタンが付き、アプリでマージの確認のダイアログが開く
- 関門がPR/MRをマージしたときにも、通知が1通届く（「マージの関門」の節）。ボタンは無く、押すとそのissueが開く

通知は受信箱のサービスがFCMで送る。Telegramの通知はエージェントが送るので、両方を設定すれば両方に届く。通知に載るのは、issueの参照、待ちの理由、タイトルだけで、質問の本文は載らない。これらはGoogleのサーバーを通る。家のWi-Fiの外では、通知は届いても、アプリからWeb表示は開けない。

1. Firebaseのプロジェクトを作り、Androidのアプリを、パッケージ名 `io.github.uskanda.switchboard` で登録する。`google-services.json` を、リポジトリの外に保存する
2. Firebaseのコンソールの「サービスアカウント」で秘密鍵（JSON）を作り、Secret Serviceに置く。鍵は標準入力から読む

   ```bash
   secret-tool store --label='switchboard fcm' service switchboard/fcm username token < firebase-adminsdk.json
   ```

3. 設定に `inbox.notify.fcm` を足し、`switchboard service install --inbox` で受信箱のサービスを置き直す。鍵も、暗号化したクレデンシャルとしてサービスに渡る。設定があると、受信箱のサービスは画面が無くても `inbox.refresh_interval` ごとに一覧を取り直す

   ```yaml
   inbox:
     notify:
       fcm:
         project_id: <Firebaseのプロジェクトのid>
         credentials_ref: switchboard/fcm
   ```

4. 署名の鍵を作る。鍵とパスワードは、リポジトリの外に置く

   ```bash
   keytool -genkeypair -v -keystore ~/keys/switchboard-app.keystore -alias switchboard -keyalg RSA -keysize 2048 -validity 10000
   ```

5. APKを作る。JDK 17と、Android SDKのplatform 37（パッケージ名は `platforms;android-37.0`）とbuild-tools 37.0.0、NDK 27.1が要る。足りなければ `sdkmanager "platforms;android-37.0" "build-tools;37.0.0" "ndk;27.1.12297006"` で入れる。`ANDROID_HOME` と `JAVA_HOME` を設定し、鍵と `google-services.json` の場所を環境変数で渡す。足りない変数があれば、Gradleの前で止まる。できたAPKは `bin/switchboard.apk` に置かれる

   ```bash
   export SWITCHBOARD_APP_KEYSTORE=~/keys/switchboard-app.keystore SWITCHBOARD_APP_KEY_ALIAS=switchboard
   export SWITCHBOARD_APP_KEYSTORE_PASSWORD=... SWITCHBOARD_APP_KEY_PASSWORD=...
   export SWITCHBOARD_APP_GOOGLE_SERVICES=~/keys/google-services.json
   make app-apk
   ```

6. APKをスマホに入れて開き、Web表示のURLを入力する。`web.yaml` の `listen` と同じIPアドレスとポートを、`http://` を付けて入力する（例：`http://192.168.0.82:8783`）。`tls` か `public_url` を書いたときは、ブラウザで開くのと同じアドレスを入力する。それ以外のアドレスで入力すると、`Host` の検査で拒まれる。URLは、画面の上の「接続先」から変えられる

アプリは、受信箱のWeb表示に、通知のトークンの登録と承認をPOSTで送る。どちらも、返答と同じ `Origin` と `Host` の検査を通る。アプリは、入力したURLを `Origin` として付ける。

### 表示の言語

受信箱のWeb表示は、ブラウザの言語が日本語なら日本語、それ以外なら英語で出す。優先する言語を複数設定したブラウザでは、並びの先頭から見て、最初に現れた日本語か英語を使う。

設定の画面の「表示」の節の「言語」で、「自動」「日本語」「English」のどれかを選べる。「自動」は、ブラウザの言語に従う。選んだ言語は、画面を読み直さずに切り替わる。選択はブラウザごとに保存し、サーバーには送らない。ログインの画面には、もう一方の言語へ切り替えるボタンが出る。

設定の画面は全員が開ける。`inbox.auth` を書いたときは、「プロジェクト」の節と追加の指示の節が、`admin_groups` の人と `owner` にだけ出る。

Androidのアプリは、自身の画面、通知のボタン、通知のチャンネルの名前を、端末の言語で出す。端末の言語が日本語なら日本語、それ以外なら英語になる。端末の言語を変えたあとは、アプリを次に起動したときに通知のボタンが切り替わる。アプリの中のWeb表示は、上と同じ決め方で言語を選ぶ。

エージェントがissueに書くコメントとTelegramの通知は、設定の `comments.language`（`en` か `ja`、既定は `en`）に従う。

```yaml
comments:
  language: ja
```

Web表示がissueに投稿する文は、投稿したときの表示の言語で書く。対象は、計画の質問への答えを「この内容で返答」が送る文と、「再実行する」が送る決まった文である。エージェントは、どちらの言語の返答も読める。

### pushとCIの失敗

エージェントは、PRかMRを作って `agent:done` にした後も、自分がpushしたコミットのCIを `poll_interval` ごとに見張る。中継につながっていても同じ間隔で見る。CIが全部終わって失敗が1つも無ければ、何も書かずに見張りをやめる。結論が `failure` か `timed_out` のものがあれば、issueを `agent:running` に戻し、「CIが失敗したので直します（1/2）」のコメントを付けて直す実行を始める。直す実行には、失敗したjob（最大3つ）のログの末尾200行を、非信頼のデータとして渡す。直した結果は同じPRにpushし、もう一度見張る。

直す回数は、1つのissueで `agent.max_fix_attempts`（既定は2）までである。上限まで直してもCIが失敗したら、issueは理由 `ci` の待ちになる。コメントには、失敗したチェック、各回の要約、ログの末尾が載る。信頼済みの人が返信するか、始めるラベルを付け直すと、回数は0から数え直す。0にすると、自動では直さない。

baseとの衝突は、ほかのPRのマージでbaseが動くたびに起き直すので、上限まで直しても衝突が残ったときは、すぐには待ちにしない。issueを順番待ちの最後尾に入れ直し、順番が来たらもう一度直す。このとき、直す回数は1から数え直す。着手のコメントには「順番待ちから再開しました（入り直し1/2）」のように書く。入り直せるのも `agent.max_fix_attempts` 回までで、それでも衝突が残ったら、issueは理由 `conflict` の待ちになる。信頼済みの人が返信すると、入り直した回数も0から数え直す。CIの失敗とpushの拒否では、入り直さない（ADR-077）。

PRで失敗したチェックが、どれもbaseのブランチの先頭でも同じ名前で失敗しているときは、baseが赤いとみなす。このときは直す実行を始めず、回数にも数えない。issueは `agent:done` のまま、「baseのCIが失敗しているため、緑に戻るまで待ちます」のコメントが1回だけ付く。baseが赤の間は、baseとの衝突も直さない。baseのCIが緑に戻ると、エージェントはClaudeを起動せずにbaseをPRのブランチへ取り込んでpushし、CIを見直す。取り込みで衝突したときは、衝突を直す実行を始める。こちらは回数に数える。

switchboardの外から、PRのブランチに別のコミットがpushされたとき（手でbaseを取り込んだときなど）は、新しいheadのCIを見張る。そのCIが失敗なく終わると、エージェントは、新しいheadと元のコミットを書いたdoneを投稿する。受信箱からは新しいheadをマージできるようになる。それまでにCIが失敗したか、PRがbaseと衝突したときは、何も書かずに見張りをやめ、直す実行は始めない（ADR-078）。

次のときは、何も書かずに見張りをやめる。

- PRが閉じられたかマージされたとき
- pushから10分たっても、CIが1つも現れないとき
- pushから6時間たっても、CIが終わらないとき
- トークンがCIを読めないとき

pushが失敗したときは、gitの出力で扱いを分ける。ネットワークなどの一時的な失敗は、同じ実行の中で3回まで試す。リモートのissueのブランチに人のコミットがある（non-fast-forward）ときは、そのブランチを取り込む直す実行を始める。直す実行には `git merge` だけを許し、強制pushはしない。トークンの権限の不足と、ブランチの保護やpre-receive hookなどリモートの規則による拒否は、理由 `push` の待ちにする。コメントには、gitの出力と、人のすべきことを書く。

```yaml
agent:
  max_fix_attempts: 2   # 0で自動の直しを切る
```

### CIのあとの判定役の実行

プロジェクトの `merge` は、PRやMRを、人を介さずにどこまでマージしてよいかを決める。値は `always`、`auto`、`never` のどれかである（ADR-089）。キーが無ければ `never` で、そのプロジェクトの動きは変わらない。値は `config.yaml` からだけ読み、受信箱のWeb表示からは変えられない。`always` と `auto` のプロジェクトでは、ここに書く判定役の実行と、次の節の関門が動く。`merge` を書いただけのプロジェクトでは、関門は判定を記録するだけで、マージしない。`merge_observe: false` を書いたプロジェクトでだけ、関門は、条件が全部そろったPR/MRをマージする。初めは、`merge_observe` を書かずに始めることを勧める。

```yaml
projects:
  - ref: gh:you/app
    merge: auto        # always、auto、never（既定）
```

`always` か `auto` のプロジェクトでは、エージェントは、自分の完了のコミットごとに、判定役の実行を1回始める。始めるのは、そのコミットのCIが失敗なく全部終わったときである。CIの無いリポジトリでは、pushの10分後に、エージェントがCIを待つのをやめたときに始める。判定役は、書き手とは別の実行である。新しいセッションで始まり、変更を書いた実行の説明は渡されない。渡されるのは、issue、信頼済みの人のコメント、baseのブランチ、コミットである。baseのブランチに `.claude/merge-rules.json` があれば、その `notes` も渡される。`always` でも渡される。関門が段階を `auto` に下げた後は、判定役の答えで判定するためである。PRのブランチの `notes` は渡されない。

判定役は、読むだけである。ツールは `Bash`、`Read`、`Glob`、`Grep` で、ファイルとgitの履歴を読める。Webには出られない。`allow_tools_extra` や受信箱のWeb表示から足した許可も渡されない（ADR-090）。判定役は、コミットを専用のworktree（`review-<issueの番号>`）で読む。エージェントは、このworktreeを判定のたびに作り、終わったら消す。前の実行がコミットしないまま残したファイルは、判定役から見えない。判定役が自分のworktreeに何かを書いたときは、エージェントが答えを捨てる。

判定役は、4つのことを答える。1つ目は、マージを止める指摘である。2つ目は、内容の下限に当たるかである。内容の下限は、認証、権限、課金、公開範囲、CIの秘密、元に戻せないデータの変更を指す。3つ目は、壊れたときの影響が大きい部分に触れるかである。4つ目は、issueの1つの目的だけに沿っているかである。エージェントは、答えをissueにコメントする。issueは `agent:done` のままで、人はいつでもマージできる。判定の間に信頼済みの人が返信すると、エージェントは判定役を止め、答えを捨てる。

判定役がマージを止める指摘を出すと、エージェントはissueを `agent:running` に戻して、直す実行を始める。そのときのコメントは「判定役がマージを止める指摘を出したので、直します（1/2）」である。直す実行には、判定役のコメントを非信頼のデータとして渡す。この直しは、CIの直しと合わせて `agent.max_fix_attempts` で数える。直しをpushしてCIが通ると、エージェントは新しいコミットで判定役をもう一度動かす。直す実行が指摘を誤りと判断してコミットを変えなかったときも、完了になり、回数に数える。そのときは、同じコミットで判定役をもう一度動かさない。issueは理由 `review` の待ちになり、コメントに指摘と、直す実行の答えが載る。指摘が誤りかどうかは、人が決める。上限まで直しても指摘が残ったときも、issueは理由 `review` の待ちになり、コメントに指摘がもう一度載る。信頼済みの人が返信すると、回数は数え直しになる。

次のときは、エージェントは「判定役は答えを出せませんでした」のコメントを付け、そのコミットで判定役を動かし直さない。

- 判定役が時間切れになったか、ターンを使い切ったか、決まった形の答えを出さずに終わったとき
- 判定役が自分のworktreeを変えたとき
- コミットのClaude Codeの設定がbaseのブランチと違うとき
- baseのブランチのルールのファイルに知らないキーがあるか、形が違うとき

次のときは、判定役の実行は始まらない。

- コミットがswitchboardの外からpushされたとき
- PR/MRがマージ済みか閉じているとき、またはheadが完了のコミットでないとき
- 別の端末がその変更を作ったとき
- CIがpushから6時間で終わらなかったとき
- エージェントが見張りを始めた時点で、完了から6時間を超えていたとき（長い停止のあとなど）
- コミットのCIが終わったあとで `merge` を書き、そのあとエージェントを再起動していないとき

判定役の実行は、`agent.max_parallel` とプロジェクトの `max_parallel` の枠を1つ使う。枠が空いていなければ、順番待ちのコメントを付けずに待つ。利用上限に当たったときは何も投稿せず、止まりが明けてからそのコミットで動かし直す。`agent status` には、判定役の実行は出ない。監査ログに `review.started` と `review.ended` が残り、実行のディレクトリにプロンプトと出力が残る。

判定役の実行のモデルとeffortは、`agent.review` で選べる。値が空のときは、`agent.model` と `agent.effort` が使われる。

```yaml
agent:
  review: { model: opus, effort: high }
```

### マージの関門

受信箱のサービスは、`merge` が `always` か `auto` のプロジェクトの完了のissueを、関門で判定する（ADR-089）。`merge` を書いただけのプロジェクトでは、関門はマージしない。判定を記録し、受信箱のWeb表示に理由を出すだけである（記録だけ）。`merge_observe: false` を書いたプロジェクトでだけ、条件が全部そろったPR/MRを、関門が受信箱のトークンでマージする。人は、どちらのときも、今までどおりマージできる。初めは記録だけで動かし、記録を見てから、関門に任せるプロジェクトを選ぶことを勧める。

```yaml
projects:
  - ref: gh:you/app
    merge: auto
    # merge_observe: false   # この行を書くと、関門がマージする。書かなければ、記録だけ
```

関門は、`inbox.refresh_interval` ごとに判定する。Web表示を開いていなくても判定する。そのとき、次のものを、受信箱のトークンでフォージから読む。

- PR/MRの状態。openか、宛先のブランチ、head、統合先との衝突である
- 変更したファイルの一覧と、ファイルのモード
- 完了のコミットのCIと、統合先のブランチの先頭のCI
- 統合先のブランチの `.claude/merge-rules.json`。`auto` のプロジェクトでだけ読む

関門が読むCIには、限りがある。GitHubでは、GitHub Actionsのjobとcommit statusを読む。ほかのアプリが付けるcheck runは読まない。GitLabでは、コミットのパイプラインのjobを読み、下流のパイプラインのjobは読まない。読まないCIが失敗していても、関門はそれを理由にしない。CIの全部がそのようなリポジトリは、CIが無いものとして扱う。

issueのコメントから使うのは、エージェントの完了のマーカーと、判定役のマーカーだけである。コメントの文、PR/MRの題と説明、差分の中身は、判断に使わない。

Web表示の1件の画面は、プロジェクトの段階と、関門がマージしない理由を示す。マージのボタンは、今までどおり押せる。`merge_observe` のプロジェクトで条件の全部を満たす変更には、記録だけにしていることを示す（理由 `observe`）。フォージがマージを断ったときは、フォージの答えを1行で添える。

関門がマージしない理由は、次のとおりである。先に当たったものが1つ出る。

| 理由 | 意味 |
|---|---|
| `stopped` | 関門が止まっている。`inbox.merge_gate.enabled` が `false` であるか、止める操作を受けたか、関門の状態のファイルを読めない |
| `shared_inbox` | `inbox.auth` にグループを書いた、共有の受信箱である |
| `observe` | 条件は全部そろっている。`merge_observe` のプロジェクトなので、関門は記録だけをする |
| `daily_limit` | 条件は全部そろっている。そのプロジェクトで関門が直近の24時間にマージした件数が、`inbox.merge_gate.max_per_day` に達している |
| `base_pending` | 条件は全部そろっている。そのプロジェクトで、関門の前のマージの後の、統合先のCIが終わっていない。同じ回にほかの変更をマージしたときも、これになる |
| `refused` | 条件は全部そろったが、フォージがマージを断った。保護の規則が承認を求めているときなどである。フォージの答えを添える |
| `forbidden` | 受信箱のトークンに、マージする権限が無い |
| `no_change_request` | 完了の投稿のマーカーに、PR/MRの番号かコミットが無い |
| `edited` | 完了の投稿か判定役のコメントを、エージェントでも信頼済みの人でもない人が編集している |
| `instruction` | 完了のあとに、信頼済みの人のコメントがある |
| `pushed` | エージェントのものでないコミットがある。または、完了のあとにコミットが増えている。マージの直前にheadが変わったときも、これになる |
| `not_open` | PR/MRがopenでない |
| `wrong_base` | PR/MRの宛先が、プロジェクトの `base_branch` でない |
| `conflict` | 統合先のブランチと衝突している |
| `computing` | フォージが、衝突の有無を計算している |
| `unreadable` | PR/MRの状態、変更したファイルの一覧、CIのどれかを読めない。一覧が切り詰められたときと、一覧にファイルが1つも無いときも、これになる。マージの呼び出しの応答が届かず、マージできたかを読めないときも、これになる |
| `ci_pending` | 完了のコミットのCIが終わっていない。GitLabで、失敗を許さないmanualのjobを人が始めていないときも、これになる |
| `ci_failed` | 完了のコミットのCIが失敗している。取り消されたCIも、これになる |
| `no_ci` | 成功したCIが無く、`verify_command` が通った印も無い |
| `base_red` | 統合先のブランチの先頭のCIが失敗している |
| `review_pending` | 完了のコミットに、判定役の答えがまだ無い |
| `review_error` | 判定役が答えを出せなかった |
| `blocking` | 判定役が、マージを止める指摘を出している |
| `floor` | 下限に当たる。下のファイルに触れたときと、判定役が内容の下限に当たると答えたときである |
| `unattended` | 定期検査のissueで、信頼済みの人のコメントが1つも無い |
| `rules_invalid` | ルールのファイルを読めないか、形が違う |
| `human_paths` | ルールの `human_paths` のファイルに触れている |
| `too_large` | ルールの `max_lines` か `max_files` を超えている |
| `critical` | 判定役が、壊れたときの影響が大きい部分に触れないと答えていない |
| `not_single` | 判定役が、issueの1つの目的だけに沿っていると答えていない |
| `not_judged` | まだ判定していない。受信箱のサービスが始まった直後か、フォージを読めなかった |

下限のファイルは、`merge` の値にかかわらず、人がマージする。次のファイルである。名前は、大文字と小文字を区別せずに比べる。

- エージェントへの指示と守り。どの階層にあっても当たる：`.claude/`、`.claude-plugin/`、`CLAUDE.md`、`CLAUDE.local.md`、`AGENTS.md`、`.mcp.json`
- どの階層にあっても当たるもの：`CODEOWNERS`、`.gitattributes`
- リポジトリの頭にあるもの：`.github/`、`.gitlab/`、`.gitlab-ci.yml`、`.gitmodules`
- プロジェクトの `protected_paths_extra` に書いたパスと、その下の全部
- シンボリックリンクとサブモジュール。変更の前か後のどちらかが当たれば、下限に当たる
- 名前に制御文字のあるファイル

名前を変えたファイルは、前の名前と後の名前の両方で確かめる。

#### ルールのファイル

`auto` のプロジェクトでは、関門は、統合先のブランチの `.claude/merge-rules.json` を読む。PR/MRのブランチにあるものは使わない。ルールを変えるPR/MRは、下限に当たるので、人がマージする。ファイルが無いときは、判定役の答えだけで決める。`always` のプロジェクトでは、このファイルを読まない。

```json
{
  "human_paths": ["migrations/**", "internal/billing"],
  "free_paths": ["docs/**", "*.md"],
  "max_lines": 300,
  "max_files": 20,
  "notes": ["課金の計算は、小さな変更でも人が見る"]
}
```

どのキーも省ける。知らないキーがあるときと、JSONとして読めないときは、関門はマージしない（理由 `rules_invalid`）。

| キー | 意味 |
|---|---|
| `human_paths` | このパスのファイルに触れた変更は、人がマージする。大文字と小文字を区別しない |
| `free_paths` | このパスのファイルは、行数とファイルの数に数えない。変更したファイルが全部ここに当たるときは、判定役の `critical` と `single` を求めない |
| `max_lines` | 足した行と消した行の合計の上限 |
| `max_files` | 変更したファイルの数の上限 |
| `notes` | 判定役に渡す文。関門は読まない |

パスは、リポジトリの頭からの全体に合わせる。`**` は階層をまたいで合う。`*` と `?` は、1つの階層の中で合う。`*` と `?` のどちらも無いパスは、そのファイルと、その名前のディレクトリの下の全部に合う。名前を変えたファイルは、前の名前か後の名前のどちらかが `human_paths` に当たれば、人がマージする。`free_paths` には、両方の名前が当たるときにだけ当たる。

#### 関門のマージ

条件が全部そろうと、関門は、完了の投稿のコミットを指定して、PR/MRをマージする。マージの直前には、覚えた値を使わずに、issueとフォージを全部読み直す。マージのしかたは、受信箱の「マージ」のボタンと同じである。issueのラベルとコメントには触らない。

関門は、マージを次のように抑える。

- 1つのプロジェクトで、1回に1件だけマージする。マージの後は、統合先に入ったコミットのCIが全部終わるまで、そのプロジェクトの次のマージを待つ（理由 `base_pending`）。CIが1つも現れないときは、10分で次に進む。fast-forwardでマージするリポジトリでは、マージのたびに10分待つ。統合先のCIが失敗で終わると、次の変更は理由 `base_red` で人に回り、プロジェクトの段階が1つ下がる（「段階が下がったとき」）
- 1つのプロジェクトで、直近の24時間にマージする件数は、`inbox.merge_gate.max_per_day`（既定は10）までである（理由 `daily_limit`）。人が押したマージは数えない
- フォージがマージを断ったときは、理由 `refused` と、フォージの答えを出す。もう一度試すのは、10分後か、issueが変わったときである

マージしたPR/MRには、関門が記録のコメントを1つ書く。issueには何も書かない。コメントを書けなくても、マージは取り消さない。コメントの言語は、`comments.language` に従う。

```markdown
### 関門がマージした

Switchboardのマージの関門が、このプルリクエストをマージした。人はマージを押していない。関門の条件は、全部そろっていた。

- 段階: `auto`
- コミット: `1f3c9ab52c0e4d7a9b1c3e5f7a9b1c3d5e7f9a1b`
- ルール: プロジェクトのルールの範囲に収まっている
- 大きさ: 3ファイル、42行
- 判定役: `blocking=0 floor=no critical=no single=yes`
- CI: 2件のチェックが通った
```

関門のマージは、次の所で分かる。

- 受信箱のWeb表示のトースト。1回のマージにつき1回出る
- プッシュ通知。`inbox.notify.fcm` を設定していれば、1回のマージにつき1通届く。ボタンは無い
- `switchboard inbox gate status` の `merged` の行
- 監査ログの `gate.merged`。記録のコメントを書けなかったときは、`gate.comment_failed` も残る

受信箱のトークンの持ち主が、ブランチの保護の規則を越えられる設定では、関門のマージも規則を越える。人が押すマージと同じ呼び出しのためである。規則を守らせたいリポジトリでは、規則を管理者にも適用する。承認を必須にした規則で、関門のマージが断られるかは、実物では確かめていない（`docs/ROADMAP.md` のV75）。

#### 関門を止める

関門は、2つの方法で止められる。受信箱のWeb表示の設定の画面にある「関門を止める」のボタンと、受信箱のサービスの端末の `switchboard inbox gate stop` である。ボタンは、管理者にだけ見える。端末のコマンドは、設定ファイルを読まないので、設定ファイルに誤りがあるときにも使える。止めると、関門は、どのプロジェクトでも判定とマージをしなくなる。動いている受信箱のサービスは、次のマージの前に、止めた印を読む。止めた印は状態ディレクトリの `inbox/gate.json` にあり、受信箱のサービスを再起動しても残る。人が押すマージは、止まっている間も今までどおりである。

再開は、受信箱のサービスの端末の `switchboard inbox gate resume` だけで行う。Web表示とAPIには、再開の操作が無い。Web表示が乗っ取られても、関門を広げられないようにするためである。

```console
$ switchboard inbox gate stop
the merge gate is stopped: it merges and judges nothing, in any project, until switchboard inbox gate resume
$ switchboard inbox gate resume
the merge gate runs again: a running inbox service judges and merges from its next listing
```

`inbox/gate.json` を読めないときも、関門は止まる。`switchboard inbox gate status` が、ファイルの場所を示す。ファイルを直すと、関門は動き出す。関門のマージの記録か、下げた段階を、このファイルに書けなかったときも、関門は止まる。理由は、受信箱のサービスのログに出る。原因を直してから、受信箱のサービスを再起動する。

設定で止めることもできる。`inbox.merge_gate.enabled` を `false` にすると、関門は、判定、記録、マージをやめる。この設定と `max_per_day` は、受信箱のサービスを再起動したときに効く。`inbox.auth` にグループを書いた共有の受信箱でも、関門は動かない。

```yaml
inbox:
  merge_gate: { enabled: false }
```

#### 段階が下がったとき

関門は、自分のマージがうまくいかなかったプロジェクトの段階を、1つ下げる。`always` は `auto` に、`auto` は `never` に下がる。きっかけは、次の2つである。

- 関門のマージが統合先へ置いたコミットで、CIが失敗した。失敗と時間切れを数え、取り消されたCIは数えない
- 関門のマージを取り消すコミットが、マージから7日以内に統合先のブランチへ入った。数えるのは、`git revert` が書く形と、GitHubとGitLabの取り消しの操作が書く形である

1つのマージは、きっかけごとに1回だけ数える。定期検査の失敗では、段階は下がらない。

関門が使う段階は、設定の `merge` と下げた段階のうち、厳しいほうである。設定の `merge` を書き換えても、下げた段階は残る。`never` に下がったプロジェクトでは、関門は、判定とマージのどちらもしない。人が押すマージは、今までどおりである。

段階が下がったことは、次の所で分かる。

- 受信箱のWeb表示の設定の画面。関門の節に、プロジェクト、設定の段階、今の段階、きっかけが出る
- プッシュ通知。`inbox.notify.fcm` を設定していれば、1回の引き下げにつき1通届く。押すと、設定の画面が開く
- `switchboard inbox gate status` のプロジェクトの行
- 監査ログの `gate.demoted`

原因を調べて直したら、受信箱のサービスの端末で、段階を戻す。コマンドは、設定ファイルを読まず、状態ディレクトリの `inbox/gate.json` だけを書く。動いている受信箱のサービスは、次の一覧の処理から、設定の段階を使う。Web表示とAPIには、戻す操作が無い。

```console
$ switchboard inbox gate status
gate: on (where merge_observe is false, it merges what meets every condition, at most 10 change requests a day in one project)
  as the configuration file says now: a running inbox service takes inbox.merge_gate and inbox.auth when it starts
projects:
  gh:you/site  always  lowered to auto since 2026-12-30 09:31 (the CI of the base branch failed after #41): switchboard inbox gate restore gh:you/site puts it back
...
$ switchboard inbox gate restore gh:you/site
gh:you/site goes by its configured merge again (the gate had lowered it from always to auto): a running inbox service takes it up at its next listing
```

戻した後に、段階を下げたマージで、もう一度下がることは無い。下がっていないプロジェクトを指すと、コマンドは何も変えず、下がっているプロジェクトの名前を示す。戻したことは、監査ログに `gate.restored` として残る。

関門は、統合先のブランチを10分ごとに読む。そのため、取り消しから引き下げまでに、10分ほどかかることがある。関門を止めている間は、CIも統合先のブランチも読まない。再開した後に読み、マージから7日以内の取り消しを数える。取り消しとして数えるコミットは、次の3つである。

- メッセージに `This reverts commit <ハッシュ>` を持つコミット。`git revert` は、この形で書く。ハッシュは、関門のマージが統合先へ置いたコミットか、マージしたPR/MRのコミットを指す。7桁以上の短いハッシュでもよい
- GitLabのプロジェクトで、メッセージに `This reverts merge request !<番号>` を持つコミット。GitLabの画面の取り消しの操作は、この形で書く
- GitHubのプロジェクトで、`Merge pull request #<番号> from <owner>/revert-<番号>-<ブランチ>` で始まるマージコミット。GitHubの画面の取り消しの操作で作ったPRをマージコミットで入れると、この形になる

人が別の言い方で書いた取り消しは、数えない。GitHubで、取り消しのPRをsquashかrebaseで入れたときも、数えないことがある。統合先に入るコミットが、元のPRを示さないためである。マージのコミットのメッセージをGitHubの既定の形から変えたときも、数えない。そのときは、`switchboard inbox gate stop` で関門を止めるか、設定の `merge` を自分で下げる。フォージの操作が書く形は、`docs/ROADMAP.md` のV78にある。

関門は、PR/MRの番号を、コミットのメッセージの文字だけで読む。別のリポジトリから取り込んだコミットが同じ番号の取り消しを名乗ると、関門は段階を下げる。`revert-<番号>-` で始まる名前を人が付けたブランチのマージでも、下げる。心当たりの無い引き下げは、監査ログで原因のコミットを確かめてから、`switchboard inbox gate restore` で戻す。

#### 記録を見る

関門は、判定が変わるたびに、状態ディレクトリの `inbox/gate-observe.jsonl` に1行を足す。1行は、時刻、issue、PR/MRの番号、コミット、段階、判定、理由を持つ。issueとPR/MRの文は持たない。同じことを、監査ログにも `gate.hold` として残す。関門がマージしたときの行は、`merged` を持つ。

`switchboard inbox gate status` は、関門が動いているか、関門の対象のプロジェクトと下がった段階、関門が直近の7日にマージしたPR/MR、記録の件数を示す。設定と状態ディレクトリだけを読む。

```console
$ switchboard inbox gate status
gate: on (where merge_observe is false, it merges what meets every condition, at most 10 change requests a day in one project)
  as the configuration file says now: a running inbox service takes inbox.merge_gate and inbox.auth when it starts
projects:
  gh:you/app   auto    merge_observe (records only: merge_observe: false lets the gate merge)
  gh:you/site  always
merged: 1 change request(s) within 24 hours, 2 within 7 days
  gh:you/site#31  #32  9d2e7c1  always  2026-12-27 21:40
  gh:you/site#40  #41  4b8a0f3  always  2026-12-30 09:12
records: 14 verdict(s) of 9 commit(s) in /home/you/.local/state/switchboard/inbox/gate-observe.jsonl
```

`switchboard inbox gate report` は、記録を、PR/MRのその後と並べて示す。1つのコミットが1行である。関門がマージしたコミットは、`merged by the gate` として並べる。関門が一度でも `merge` と判定したコミットは、`merge` として並べる。記録だけのプロジェクトで、関門がマージしたはずのコミットである。それ以外のコミットは、最後の判定を並べる。PR/MRの今の状態は、受信箱のトークンでフォージから読む。`--json` を付けると、同じ行をJSONで出す。

```console
$ switchboard inbox gate report
ISSUE          CHANGE  COMMIT   LEVEL  VERDICT            SINCE
gh:you/app#50  #51     1f3c9ab  auto   merge              merged as judged
gh:you/app#52  #53     77e01d2  auto   hold: human_paths  merged as judged
gh:you/app#54  #55     c90b3f0  auto   merge              merged after more commits

gh:you/app: 3 commits judged; the gate would have merged 2 (1 merged as judged, 1 merged after more commits) and held 1
```

`SINCE` は、PR/MRのその後である。`merged as judged` は、そのコミットのままマージされたことを示す。`merged after more commits` は、コミットが足されてからマージされたことを示す。関門が `merge` と判定したのに、コミットが足されたか、マージされずに閉じられた変更は、関門がマージしていたら直しが要った変更である。この数を見て、関門に任せるかを決める。関門がマージしたコミットのあるプロジェクトでは、最後の行が `the gate merged 1, would have merged 2` のように、2つを分けて数える。

### 利用上限とクオータ

実行がAIサービスの利用上限に当たると、エージェントはそのissueを `agent:ready` に戻し、上限で止まったことと再開の時刻を書いた順番待ちのコメントを1つ付ける。待ちにはせず、通知もしない。端末は、その時刻まで新しい実行を始めない。この間に始まるはずだったissueも、再開の時刻を書いた順番待ちのコメントが付く。動いている実行は止めない。時刻を過ぎると、止まったissueを同じ周期のまま再開する。実装の実行なら、前の実行が上限で止まったことをプロンプトに足す。そのうえで、worktreeの変更から続けさせる。サービスが解除時刻を伝えないときは、`agent.limit_wait`（既定は30分）だけ待つ。止めた状態は状態ディレクトリの `pause.json` に残り、エージェントを再起動しても引き継ぐ。CIやpushを直す実行が上限に当たったときは、理由 `error` の待ちになり、自動で直す回数には数えない。

`claude.auth: api_key` のときは、各実行の費用（claudeが報告する `total_cost_usd`）を `cost.json` に日と月で積み上げる。`quota.daily_usd` か `quota.monthly_usd` に達すると、次の日か次の月の0時（端末の時刻）まで新しい実行を始めず、issueは理由 `quota` の順番待ちになる。確かめるのは実行を始める前だけで、実行の途中では止めない。`subscription` のときは費用を数えない。そのとき `quota` を書くと、`switchboard doctor` で警告が出る。

```yaml
agent:
  limit_wait: 30m       # 解除時刻が分からない上限の後に待つ時間
quota:                  # claude.auth: api_key のときだけ使う。書かない項目は無効
  daily_usd: 20
  monthly_usd: 300
```

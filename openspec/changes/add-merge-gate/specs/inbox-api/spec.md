# Spec Delta

## ADDED Requirements

### Requirement: 関門の状態の項目
関門の対象のプロジェクトの完了のissueについて、一覧の要素と詳細は、`gate` を持たなければならない（MUST）。`gate` は、今の段階（`always` か `auto`）、判定（`merge` か `hold`）、マージしない理由、判定した時刻を持つ。
判定 `merge` は、関門がそのPR/MRをマージ済みであることを示す。条件がそろっていて、まだマージしていない変更の `gate` は、判定 `hold` と、待っている理由（`observe`、`daily_limit`、`base_pending` など）を持つ。
理由が `refused` のとき、`gate` は、フォージの答えを `detail` に持つ。`detail` は1行で、200字までである。`detail` に載せるのは、フォージがマージを断ったときの答えだけである。
関門がまだ判定していないissueの `gate` は、判定 `hold` と理由 `not_judged` を持つ。
関門の対象でないプロジェクトのissueでは、`gate` を出さない。
関門の対象のプロジェクトがあるとき、一覧は、関門の全体の状態を `gate_state` に持たなければならない（MUST）。`gate_state` は、関門が動いているかと、止まっている理由を持つ。理由は、設定（`config`）、共有の受信箱（`shared_inbox`）、止める操作（`manual`）、読めない状態のファイル（`state`）のどれかである。段階の下がったプロジェクトの一覧（`demoted`）も持つ。一覧の各件は、プロジェクトのref、設定の段階、今の段階、きっかけ、きっかけになったマージのissueとPR/MRの番号、下がった時刻を持つ。きっかけは、統合先のCIの失敗（`base_ci`）か、取り消し（`revert`）である。一覧に載るのは、今の段階が設定の段階より厳しいプロジェクトだけである。
一覧は、関門がマージした結果を `gate_results` に持たなければならない（MUST）。各件は、ref、PR/MRの番号、コミット、段階、マージした時刻を持つ。結果は、マージから24時間で消す。
`gate` と `gate_results` は、判定役のコメントの本文を載せてはならない（MUST NOT）。

#### Scenario: CIを待っている完了の項目
- **WHEN** `merge: auto` のプロジェクトの `gh:o/r#50` が完了し、CIが終わっていないときに、一覧を求める
- **THEN** そのissueの要素の `gate` は、段階 `auto`、判定 `hold`、理由 `ci_pending` を持つ

#### Scenario: まだ判定していない
- **WHEN** 受信箱のサービスが始まった直後で、関門が `gh:o/r#50` をまだ判定していないときに、一覧を求める
- **THEN** そのissueの要素の `gate` は、判定 `hold`、理由 `not_judged` を持つ

#### Scenario: 関門がマージした
- **WHEN** 関門が `gh:o/r#50` のPR #51をマージしたあとに、一覧を求める
- **THEN** `gate_results` に `gh:o/r#50` の件がある。25時間後の一覧には無い

#### Scenario: 段階が下がっている
- **WHEN** 関門がマージした `gh:o/r#50` のPR #9のコミットで統合先のCIが失敗し、`always` の `gh:o/r` の段階が下がる
- **THEN** 一覧の `gate_state.demoted` に、`gh:o/r`、設定の段階 `always`、今の段階 `auto`、きっかけ `base_ci`、`gh:o/r#50`、番号9の件がある

#### Scenario: 対象でないプロジェクト
- **WHEN** `merge` の無いプロジェクトの完了のissueがあるときに、一覧を求める
- **THEN** そのissueの要素に `gate` は無い

### Requirement: 関門を止める操作
APIは、`POST /v1/gate/stop` で、関門を止めなければならない（MUST）。止めたあと、受信箱のサービスは、どのプロジェクトでも関門のマージをしない。
既に止まっているとき、APIは、誤りにせず、同じ結果を返さなければならない（MUST）。
APIは、止めた操作を監査ログに記録し、一覧のキャッシュを捨てなければならない（MUST）。
止めた印を状態ディレクトリに書けなかったとき、APIは、誤りを返さなければならない（MUST）。
`<inbox.auth>` を書いた構成では、APIは、管理者でない人の止める操作を断らなければならない（MUST）。

#### Scenario: 止める
- **WHEN** 関門が動いているときに、止める操作を求める
- **THEN** 204が返り、そのあとの一覧の `gate_state` は、止める操作で止まっていることを示す

#### Scenario: 管理者でない人が止める
- **WHEN** `<inbox.auth>` を書いた構成で、管理者でないメンバーが、止める操作を求める
- **THEN** 403が返り、止めた印は書かれない

#### Scenario: 2回止める
- **WHEN** 関門が止まっているときに、止める操作をもう一度求める
- **THEN** 204が返り、関門は止まったままである

### Requirement: 関門を広げる操作を持たない
APIは、次の操作を持ってはならない（MUST NOT）。関門の再開、下がった段階の戻し、`merge` と `merge_observe` の書き換え、`<inbox.merge_gate>` の書き換えである。
プロジェクトの追加で足す項目に、APIは `merge` と `merge_observe` を書いてはならない（MUST NOT）。

#### Scenario: Web表示から足したプロジェクト
- **WHEN** APIで `gh:uskanda/notes` を追加する
- **THEN** 足される項目に `merge` は無く、そのプロジェクトで関門はマージしない

#### Scenario: 再開を求める
- **WHEN** 関門が止まっているときに、`POST /v1/gate/resume` を送る
- **THEN** 404が返り、関門は止まったままである

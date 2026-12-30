package agent

import (
	"time"

	"github.com/uskanda/switchboard/internal/postfmt"
)

// texts are the fixed parts of what the agent posts, in one language (comments.language).
type texts struct {
	questionTitle, permissionTitle, errorTitle, verifyTitle, doneTitle string

	soFar, question, noQuestion, denied, reply string

	timeout, interrupted, maxTurns, failed, noDeclaration, prepare, start, sandbox string
	configChanged, verifyFailed, notPushed, pushFailed, prFailed, mrFailed         string
	// A setup command that failed, ran out of time, or left changes git sees (paths, or only content) in the worktree.
	setupFailed, setupTimeout, setupChanged, setupChangedContent       string
	pr, mr, verified, notVerified, prSummary, prVerification, withheld string
	prUpdated, mrUpdated                                               string // the done line of a reused change request
	claim, multipleStarts                                              string

	// A push the agent does not fix: the title, why for each kind, and the heading of git's output.
	pushTitle, pushAuth, pushRule, pushMoved, gitOutput string
	// The claims of fix runs: of a CI failure (attempt, limit, checks), of a branch that moved on, and of a conflict
	// with the base (attempt, limit).
	fixCI, fixPush, fixConflict string
	// The line a claim adds for a conflict fix taken up from the queue past the fix limit (round, limit), and the
	// queued comment that put it back there: the title and the text (change request, fixes made, round, limit).
	fixRequeued, requeueTitle, requeued string
	// The note of a done issue that waits for its red base (branch, the failed checks of the base).
	baseNote string
	// The done post of the base merged once it is green again (branch).
	baseMerged string
	// The done post of a commit pushed from outside switchboard, once its CI passed (the commit of the agent's
	// latest done, the commit pushed).
	adopted string
	// The wait after the CI failed for good: the title, the lead (change request, fixes made, limit; or the change
	// request alone when fixes are off), the headings, and the reply hint.
	ciTitle, ciFailed, ciNoFixes, ciChecks, ciAttempts, ciAttempt, ciLog, ciReply string
	// The wait after the change request kept conflicting with its base: the title and the lead, as for the CI, and
	// the sentence on the times it went back to the queue (times, limit).
	conflictTitle, conflictFailed, conflictNoFixes, conflictRequeues string

	// The queued comment: on the host's limit (host name, value) or on the project's (value), and on a pause of the
	// host for a usage limit or the API quota (host name, when it ends).
	queuedHost, queuedProject, queuedLimit, queuedQuota string
	// A run that hit a usage limit: the title and the text of its queued comment (host name, when the pause ends),
	// and the reason of a fix run's wait on it (host name, when).
	limitTitle, limitQueued, limitFix string

	// The comments of the plan stage: the titles, the hints on how to answer, the note on discarded changes, the
	// label of the plan's title, the bold start of a question's recommendation (with its label), and the heading of
	// the questions that only confirm the recommended answer. The web inbox reads that heading in both languages.
	planQuestionsTitle, planTitle, planQuestionsHint, planHint, planDiscarded, planLabel, planRecommended, planChecks string
	// fetched heads the pages a plan run read (ADR-074); fetchedMore, with the count, stands for those past the first
	// maxFetched.
	fetched, fetchedMore string
	// The issue of a scheduled check: its title (name), what failed (base, commit, command, how), how it ended (exit
	// code, or timeout), the heading of the output, what stands for it when there is none or in a public repository
	// (host, run), how to have it fixed (start label), and the comment when the check passes again (name, commit).
	checkTitle, checkFailed, checkExit, checkTimeout, checkOutput, checkNoOutput, checkPublic, checkHint, checkPassed string
	// checkData follows checkHint or checkAuto in the issue. checkAuto (label) says that the agent started a run by
	// itself, and checkAutoOver that the weekly limit kept it from doing so.
	checkData, checkAuto, checkAutoOver string
	// What follows checkPassed: the agent closes the issue, or leaves it open as a run was started on it.
	checkClosed, checkKept string
	// planImageDropped is the line of a question whose images, or some of them, could not be attached (ADR-069).
	planImageDropped string
	// The comment of a plan run that skipped the questions and the approval: its title and its first line; and the
	// error when the run that implements the plan could not be started (the cause).
	planSkippedTitle, planSkipped, planSkipFailed string
	// The round of alignment questions of an auto cycle (ADR-080): its title and the note under the title; and the
	// title and the first line of the skip comment of the plan run after it.
	planAlignTitle, planAlign, planAlignedTitle, planAligned string

	// The note of a review run (ADR-089): its title and the title of one that gave no answer (the commit, in
	// backquotes), the line under the title, the heading of the findings, the line when there are none, the line for
	// the findings left out (count), the heading of the answers, the three answers (yes, no or unsure, in words), and
	// the heading of the summary.
	reviewTitle, reviewErrorTitle, reviewLead, reviewFindings, reviewNone, reviewMore string
	reviewAnswers, reviewFloor, reviewCritical, reviewSingle, reviewSummary           string
	reviewYes, reviewNo, reviewUnsure                                                 string
	// Why a review run gave no answer: the Claude Code configuration of the commit differs (the files), the run
	// changed its worktree, the rules on the base branch cannot be read (the file, the cause).
	reviewConfig, reviewChanged, reviewRules string
	// The claim of a fix run of what a review found (attempt, limit), and the wait when the review still finds
	// something past the fix limit: the title and the lead, as for the CI.
	fixReview, reviewWaitTitle, reviewFailed, reviewNoFixes, reviewUnchanged string

	// The progress comment of a run: its heading, the separators of a line, and a line withheld for a secret.
	progressTitle, toolSep, purposeSep, noTools, progressWithheld string
	hours, minutes                                                string // elapsed-time formats

	// The images of a done run (ADR-051): the line of the done post, the title of the comment that attaches them, the
	// heading of the files left out and why each was, and the lines of an attachment that failed.
	shotsNext, shotsTitle, shotsSkipped, shotsTooLarge, shotsTooMany, shotsNotImage, shotsFailed, shotsNoAttach string
}

var english = texts{
	questionTitle:   "The agent has a question",
	permissionTitle: "The agent was refused an operation",
	errorTitle:      "The run stopped",
	verifyTitle:     "The work did not pass the checks",
	doneTitle:       "The work is done",

	soFar:      "What was done",
	question:   postfmt.QuestionEnglish,
	noQuestion: "The run did not state a question. Reply with how to proceed.",
	denied:     "Refused operations",
	reply:      "Reply to this issue to run the agent again.",

	timeout:       "The run took longer than %s and was stopped.",
	interrupted:   "The run was interrupted: the agent stopped while it ran.",
	maxTurns:      "The run reached the turn limit (%d turns).",
	failed:        "claude ended with an error: %s.",
	noDeclaration: "The run ended without a valid declaration of its outcome: %s.",
	prepare:       "The worktree could not be prepared: %s",
	start:         "claude could not be started: %s",
	sandbox:       "The sandbox of the run is unavailable, so claude was not started: %s",

	configChanged: "The Claude Code configuration in the worktree differs from the base branch, so claude was not started: %s. Restore these files, then reply.",
	verifyFailed:  "`%s` failed. The end of its output:",
	setupFailed:   "The setup command `%s` failed, so claude was not started. The end of its output:",
	setupTimeout:  "The setup command `%s` ran longer than the timeout (%s), so claude was not started. The end of its output:",
	setupChanged:  "The setup command `%s` left changes that git sees in the worktree, so claude was not started. Make the command write only to ignored paths. The changed paths:",

	setupChangedContent: "The setup command `%s` changed the content of tracked files in the worktree, so claude was not started. Make the command write only to ignored paths.",
	notPushed:           "The branch was not pushed:",
	pushFailed:          "The branch could not be pushed: %s",
	prFailed:            "The branch was pushed, but the pull request could not be opened: %s",
	mrFailed:            "The branch was pushed, but the merge request could not be opened: %s",

	pr:             "Pull request: %s",
	prUpdated:      "Pull request updated: %s",
	mrUpdated:      "Merge request updated: %s",
	claim:          "Started on host %s.",
	queuedHost:     "Queued: host %s runs as many issues at once as it may (%d). This issue starts when a run ends.",
	queuedProject:  "Queued: this project runs as many issues at once as it may (%d). This issue starts when one of its runs ends.",
	queuedLimit:    "Queued: host %s hit a usage limit of the AI service, so it starts no new run until %s. This issue starts after that.",
	queuedQuota:    "Queued: the runs of host %s reached the API quota, so it starts no new run until %s. This issue starts after that.",
	limitTitle:     "The run hit a usage limit",
	limitQueued:    "The run stopped partway because it hit a usage limit of the AI service, and the issue is back in the queue. Host %s starts no new run until %s; after that, the agent resumes this issue from the changes in its worktree.",
	limitFix:       "The fix run stopped partway because it hit a usage limit of the AI service. Host %s starts no new run until %s.",
	multipleStarts: "More than one start label is on the issue (%s), so the agent cannot tell which run was asked for. Put exactly one of them on the issue to start again.",

	planQuestionsTitle: "The agent has questions for the plan",
	planTitle:          "The plan is ready for approval",
	planQuestionsHint:  "Reply `%s` to accept the recommended answers, or `%s q2 is B` to change some of them.",
	planHint:           "Reply `%s` to approve this plan and start the work. To change it, reply with what to change.",
	planDiscarded:      "The run changed the worktree although the plan stage changes nothing; those changes were discarded.",
	fetched:            "Pages read",
	fetchedMore:        "and %d more",
	planLabel:          "Plan:",
	planRecommended:    "Recommended: %s",
	planChecks:         "Please check the recommended answers",
	planImageDropped:   "_Some images of this question could not be attached._",
	planSkippedTitle:   "Implementing the plan without questions",
	planSkipped:        "The requirements are clear, so the agent skips the questions and the approval and implements this plan now.",
	planSkipFailed:     "The plan run found nothing to ask, but the run that implements the plan could not be started: %s",
	planAlignTitle:     "A few points to settle before the implementation",
	planAlign:          "The change is small, so after your answers the agent implements it without asking you to approve a plan.",
	planAlignedTitle:   "Implementing the plan with your answers",
	planAligned:        "Your answers settle the open points, so the agent skips the plan approval and implements this plan now.",
	mr:                 "Merge request: %s",
	verified:           "`%s` passed.",
	notVerified:        "No verify_command is configured, so this change was not verified.",
	prSummary:          "Summary",
	prVerification:     "Verification",
	withheld:           "The text was withheld because it looks like it contains a secret. It is kept in the agent's run directory for run %s.",

	pushTitle: "The branch could not be pushed",
	pushAuth:  "The forge refused the agent's token: it failed to authenticate or may not write to the repository. Check that the agent's token is valid and may write the repository's contents, then reply.",
	pushRule:  "A rule of the remote refused the push: branch protection, a pre-receive hook, a push rule, or a size limit. Read the remote's message below. To have the agent change its commits to meet the rule, reply with what to change.",
	pushMoved: "The issue branch on the remote has commits the worktree does not, and the agent already made %d fix run(s) for this issue (the limit is %d). Merge or reset the branch, then reply.",
	gitOutput: "git's output",

	fixCI:       "The CI failed, so the agent fixes it (%d/%d): %s",
	fixPush:     "The push was refused because the issue branch on the remote moved on, so the agent merges it (%d/%d).",
	fixConflict: "The change request conflicts with the base branch, so the agent merges the base (%d/%d).",
	fixRequeued: "Taken up from the queue (requeue %d/%d).",
	baseMerged:  "The CI of the base branch %s passes again, so the agent merged the base into this branch. The CI runs again.",
	adopted:     "Commits were pushed to the change request from outside switchboard (%s → %s). Their CI ended without a failure, so the inbox now merges %[2]s.",

	requeueTitle: "The conflict fix went back to the queue",
	requeued:     "%s still conflicts with the base branch after %d automatic fix run(s), so the issue went back to the end of the queue (requeue %d/%d). When its turn comes, the agent fixes the conflict again and counts the fixes from 1.",
	baseNote:     "The CI of the base branch fails as well (%s: %s), so this waits until it passes again. Then the agent merges the base and watches the CI again.",

	ciTitle:    "The CI still fails",
	ciFailed:   "The CI of %s failed again after %d automatic fix run(s); the limit is %d.",
	ciNoFixes:  "The CI of %s failed. Automatic fixes are off (agent.max_fix_attempts is 0).",
	ciChecks:   "Failed checks",
	ciAttempts: "Fix runs",
	ciAttempt:  "Fix %d",
	ciLog:      "End of the log of %s",
	ciReply:    "Reply to this issue to run the agent again; the count of automatic fixes then starts over.",

	reviewTitle:      "Review of commit %s",
	reviewErrorTitle: "The review of commit %s gave no answer",
	reviewLead:       "A review run read the change after its CI passed: a run of its own that only reads, apart from the run that made the change.",
	reviewFindings:   "Findings that stop a merge",
	reviewNone:       "The review found nothing that stops a merge.",
	reviewMore:       "…and %d more.",
	reviewAnswers:    "Answers",
	reviewFloor:      "Touches sign-in, permissions, billing, who can see or reach something, the secrets of the CI, or stored data in a way that cannot be undone: %s",
	reviewCritical:   "Touches a part of the project that does much harm when it breaks: %s",
	reviewSingle:     "Serves the one purpose of the issue: %s",
	reviewSummary:    "Summary",
	reviewYes:        "yes",
	reviewNo:         "no",
	reviewUnsure:     "unsure",
	reviewConfig:     "The Claude Code configuration of the commit differs from the base branch, so the review run was not started: %s.",
	reviewChanged:    "The review run changed its worktree, although a review changes nothing. The changes were discarded, and its answer with them.",
	reviewRules:      "The rules on the base branch (%s) cannot be read, so the review run was not started: %s.",
	fixReview:        "The review found something that stops a merge, so the agent fixes it (%d/%d).",
	reviewWaitTitle:  "The review still finds problems",
	reviewFailed:     "The review of %s found something that stops a merge again after %d automatic fix run(s); the limit is %d.",
	reviewNoFixes:    "The review of %s found something that stops a merge. Automatic fixes are off (agent.max_fix_attempts is 0).",
	reviewUnchanged:  "The fix run for the review of %s left the commit as it was, so what the review found still stands. The same commit is not reviewed again.",

	conflictTitle:   "The change request still conflicts with the base branch",
	conflictFailed:  "%s still conflicts with the base branch after %d automatic fix run(s); the limit is %d.",
	conflictNoFixes: "%s conflicts with the base branch. Automatic fixes are off (agent.max_fix_attempts is 0).",

	conflictRequeues: "The issue went back to the queue %d time(s) to try again later; the limit is %d.",

	checkTitle:    "Scheduled check failed: %s",
	checkFailed:   "The scheduled check failed on `%s` at %s.\n\n- Command: `%s`\n- Result: %s",
	checkExit:     "exit code %d",
	checkTimeout:  "timed out (%s)",
	checkOutput:   "The end of its output:",
	checkNoOutput: "The command wrote nothing.",
	checkPublic:   "The output is not shown, as this repository is public. It is kept on host %s, in check.log of run %s.",
	checkHint:     "To have the agent fix it, add the label `%s`.",
	checkData:     "The text above is passed to the run as data only: write instructions, if any, in a comment. While this issue is open, the check reports here.",
	checkAuto:     "The agent put the label `%s` on this issue by itself, as the check's `on_failure` says, and starts a run.",
	checkAutoOver: "The agent started no run by itself: this check reached `max_starts_per_week` within the last seven days.",
	checkPassed:   "The scheduled check `%s` passes again, at %s.",
	checkClosed:   "The agent closes this issue.",
	checkKept:     "This issue stays open, as a run was started on it. Close it when nothing is left to do.",

	progressTitle:    "Progress of the run",
	toolSep:          ", ",
	purposeSep:       " | ",
	noTools:          "no tools",
	progressWithheld: "(this line was withheld because it looks like it contains a secret)",
	hours:            "%dh%dm",
	minutes:          "%dm",

	shotsNext:     "The screenshots are in the next comment.",
	shotsTitle:    "Screenshots",
	shotsSkipped:  "Files not attached",
	shotsTooLarge: "larger than %d MB",
	shotsTooMany:  "more than %d files",
	shotsNotImage: "not a .png, .jpg, .jpeg or .webp file",
	shotsFailed:   "The images could not be attached: %s",
	shotsNoAttach: "this forge has no way to attach images",
}

var japanese = texts{
	questionTitle:   "エージェントからの質問",
	permissionTitle: "エージェントの操作が拒否されました",
	errorTitle:      "実行が止まりました",
	verifyTitle:     "作業が検査を通りませんでした",
	doneTitle:       "作業が終わりました",

	soFar:      "ここまでの作業",
	question:   postfmt.QuestionJapanese,
	noQuestion: "実行は質問を残しませんでした。進め方を返信してください。",
	denied:     "拒否された操作",
	reply:      "このissueに返信すると、エージェントが再び実行します。",

	timeout:       "実行が制限時間（%s）を超えたため止めました。",
	interrupted:   "実行が中断されました。実行の途中でエージェントが止まりました。",
	maxTurns:      "実行がターン数の上限（%dターン）に達しました。",
	failed:        "claudeがエラーで終わりました：%s。",
	noDeclaration: "実行は、正しい終了の宣言をせずに終わりました：%s。",
	prepare:       "worktreeを用意できませんでした：%s",
	start:         "claudeを起動できませんでした：%s",
	sandbox:       "実行のsandboxを使えないため、claudeを起動しませんでした：%s",

	configChanged: "worktreeのClaude Codeの設定が基準ブランチと異なるため、claudeを起動しませんでした：%s。これらのファイルを元に戻してから返信してください。",
	verifyFailed:  "`%s` が失敗しました。出力の末尾：",
	setupFailed:   "準備のコマンド `%s` が失敗したため、claudeを起動しませんでした。出力の末尾：",
	setupTimeout:  "準備のコマンド `%s` がタイムアウト（%s）を超えたため、claudeを起動しませんでした。出力の末尾：",
	setupChanged:  "準備のコマンド `%s` が、gitから見える変更をworktreeに残したため、claudeを起動しませんでした。コマンドが無視の対象のパスだけに書くようにしてください。変わったパス：",

	setupChangedContent: "準備のコマンド `%s` が、worktreeの追跡しているファイルの内容を変えたため、claudeを起動しませんでした。コマンドが無視の対象のパスだけに書くようにしてください。",
	notPushed:           "ブランチをpushしませんでした：",
	pushFailed:          "ブランチをpushできませんでした：%s",
	prFailed:            "ブランチはpushしましたが、PRを作れませんでした：%s",
	mrFailed:            "ブランチはpushしましたが、MRを作れませんでした：%s",

	pr:             "PR：%s",
	prUpdated:      "PRを更新しました：%s",
	mrUpdated:      "MRを更新しました：%s",
	claim:          "端末%sで実行を始めます。",
	queuedHost:     "順番待ちにしました。端末%sで同時に動かせる実行の上限（%d）に達しています。実行が1つ終わると始めます。",
	queuedProject:  "順番待ちにしました。このプロジェクトで同時に動かせる実行の上限（%d）に達しています。このプロジェクトの実行が1つ終わると始めます。",
	queuedLimit:    "順番待ちにしました。端末%sはAIサービスの利用上限に当たったため、%sまで新しい実行を始めません。その時刻を過ぎたら始めます。",
	queuedQuota:    "順番待ちにしました。端末%sの実行の費用がAPIのクオータに達したため、%sまで新しい実行を始めません。その時刻を過ぎたら始めます。",
	limitTitle:     "利用上限で止まりました",
	limitQueued:    "実行は、AIサービスの利用上限に当たって途中で止まりました。issueは順番待ちに戻しました。端末%sは%sまで新しい実行を始めません。その時刻を過ぎたら、worktreeの変更を引き継いで、このissueを自動で再開します。",
	limitFix:       "直す実行は、AIサービスの利用上限に当たって途中で止まりました。端末%sは%sまで新しい実行を始めません。",
	multipleStarts: "始めるラベルが2つ以上付いているため（%s）、どの実行を求められたのか分かりません。どれか1つだけを付け直すと、もう一度始めます。",

	planQuestionsTitle: "計画についての質問",
	planTitle:          "計画の承認のお願い",
	planQuestionsHint:  "推奨どおりでよければ `%s`、変えたい問いがあれば `%s q2はB` のように返答してください。",
	planHint:           "この計画で進めるなら `%s` と返答してください。直してほしいところがあれば、そのまま返答してください。",
	planDiscarded:      "計画の段階では何も変えないはずの実行がworktreeを変えたため、その変更を捨てました。",
	fetched:            "参照したページ",
	fetchedMore:        "ほか%d件",
	planLabel:          "計画：",
	planRecommended:    "推奨：%s",
	planChecks:         "推奨でよいか確認してほしい問い",
	planImageDropped:   "_この問いの画像の一部を付けられませんでした。_",
	planSkippedTitle:   "質問と承認を省いて実装します",
	planSkipped:        "要件が明確なので、質問と承認を省いて実装します。",
	planSkipFailed:     "計画の実行は質問を省けると判断しましたが、計画を実装する実行を始められませんでした：%s",
	planAlignTitle:     "実装の前に確かめたい点",
	planAlign:          "小さな変更なので、返答をもらったら計画の承認を待たずに実装します。",
	planAlignedTitle:   "返答をもとに実装します",
	planAligned:        "返答で確かめたい点が決まったので、計画の承認を省いて実装します。",
	mr:                 "MR：%s",
	verified:           "`%s` が通りました。",
	notVerified:        "verify_commandが設定されていないため、この変更は検証していません。",
	prSummary:          "概要",
	prVerification:     "検証",
	withheld:           "秘密情報を含むように見えるため、本文を伏せました。本文は、エージェントの実行ディレクトリ（実行 %s）に残っています。",

	pushTitle: "ブランチをpushできませんでした",
	pushAuth:  "フォージがエージェントのトークンを拒否しました。認証に失敗したか、リポジトリへの書き込みの権限がありません。エージェントのトークンが有効で、リポジトリの内容を書き込めることを確かめてから返信してください。",
	pushRule:  "リモートの規則がpushを拒否しました。ブランチの保護、pre-receive hook、push rule、サイズの上限のどれかです。下のリモートのメッセージを確かめてください。規則に合うようにエージェントにコミットを直させたいときは、直す内容を返信してください。",
	pushMoved: "リモートのissueのブランチに、worktreeに無いコミットがあります。このissueでは、エージェントは既に%d回直しました（上限は%d回）。ブランチを取り込むか戻してから返信してください。",
	gitOutput: "gitの出力",

	fixCI:       "CIが失敗したので直します（%d/%d）：%s",
	fixPush:     "リモートのissueのブランチが先に進んでいてpushが拒否されたので、取り込んで直します（%d/%d）。",
	fixConflict: "変更要求がbaseと衝突しているので、baseとの衝突を解消します（%d/%d）。",
	fixRequeued: "順番待ちから再開しました（入り直し%d/%d）。",
	baseMerged:  "base（%s）のCIが緑に戻ったので、baseを取り込みました。CIをもう一度見ます。",
	adopted:     "switchboardの外から、変更要求にコミットがpushされました（%s → %s）。そのCIが失敗なく終わったので、受信箱からは%[2]sをマージします。",

	requeueTitle: "衝突の直しを順番待ちに回しました",
	requeued:     "%sは、%d回自動で直した後もbaseと衝突しています。issueを順番待ちの最後尾に戻しました（入り直し%d/%d）。順番が来たら、直す回数を1から数え直して、もう一度衝突を直します。",
	baseNote:     "baseのCIが失敗しているため、緑に戻るまで待ちます（%s：%s）。緑に戻ったら、baseを取り込んでCIを見直します。",

	ciTitle:    "CIが失敗したままです",
	ciFailed:   "%sのCIが、%d回自動で直した後も失敗しました。上限は%d回です。",
	ciNoFixes:  "%sのCIが失敗しました。自動で直す設定は切ってあります（agent.max_fix_attemptsが0）。",
	ciChecks:   "失敗したチェック",
	ciAttempts: "直す実行",
	ciAttempt:  "%d回目",
	ciLog:      "%sのログの末尾",
	ciReply:    "このissueに返信すると、エージェントが再び実行します。自動で直す回数は数え直します。",

	reviewTitle:      "判定役の答え（コミット%s）",
	reviewErrorTitle: "判定役は答えを出せませんでした（コミット%s）",
	reviewLead:       "判定役は、CIが通ったあとに変更を読む実行です。変更を書いた実行とは別の実行で、読むだけです。",
	reviewFindings:   "マージを止める指摘",
	reviewNone:       "マージを止める指摘は、ありませんでした。",
	reviewMore:       "ほかに%d件あります。",
	reviewAnswers:    "答え",
	reviewFloor:      "認証、権限、課金、公開範囲、CIの秘密、元に戻せないデータの変更に触れる：%s",
	reviewCritical:   "壊れたときの影響が大きい部分に触れる：%s",
	reviewSingle:     "issueの1つの目的だけに沿っている：%s",
	reviewSummary:    "要約",
	reviewYes:        "はい",
	reviewNo:         "いいえ",
	reviewUnsure:     "分からない",
	reviewConfig:     "コミットのClaude Codeの設定が基準ブランチと異なるため、判定役を起動しませんでした：%s。",
	reviewChanged:    "何も変えないはずの判定役が、自分のworktreeを変えました。その変更と、その答えを捨てました。",
	reviewRules:      "基準ブランチのルール（%s）を読めないため、判定役を起動しませんでした：%s。",
	fixReview:        "判定役がマージを止める指摘を出したので、直します（%d/%d）。",
	reviewWaitTitle:  "判定役の指摘が残っています",
	reviewFailed:     "%sは、%d回自動で直した後も、判定役がマージを止める指摘を出しました。上限は%d回です。",
	reviewNoFixes:    "%sに、判定役がマージを止める指摘を出しました。自動で直す設定は切ってあります（agent.max_fix_attemptsが0）。",
	reviewUnchanged:  "%sの判定役の指摘を直す実行は、コミットを変えませんでした。判定役の指摘は残っています。同じコミットは、もう一度は判定しません。",

	conflictTitle:   "baseとの衝突が残っています",
	conflictFailed:  "%sは、%d回自動で直した後もbaseと衝突しています。上限は%d回です。",
	conflictNoFixes: "%sがbaseと衝突しています。自動で直す設定は切ってあります（agent.max_fix_attemptsが0）。",

	conflictRequeues: "順番待ちに%d回入り直しても解けませんでした。入り直しの上限は%d回です。",

	checkTitle:    "定期検査が失敗しました：%s",
	checkFailed:   "`%s` の %s で、定期検査が失敗しました。\n\n- コマンド：`%s`\n- 結果：%s",
	checkExit:     "終了コード %d",
	checkTimeout:  "タイムアウト（%s）",
	checkOutput:   "出力の末尾：",
	checkNoOutput: "コマンドの出力はありませんでした。",
	checkPublic:   "公開リポジトリのため、出力は載せていません。端末 %s の、実行 %s の check.log に残っています。",
	checkHint:     "エージェントに直させるには、ラベル `%s` を付けます。",
	checkData:     "上の本文は、実行にはデータとしてだけ渡します。指示があれば、コメントに書いてください。このissueが開いている間、同じ検査の結果はここに書きます。",
	checkAuto:     "検査の `on_failure` の設定に従い、エージェントがラベル `%s` を付けて実行を始めます。",
	checkAutoOver: "エージェントは実行を始めませんでした。この検査が、直近7日間に `max_starts_per_week` の回数だけ実行を始めているためです。",
	checkPassed:   "定期検査 `%s` は、%s で成功に戻りました。",
	checkClosed:   "エージェントがこのissueを閉じます。",
	checkKept:     "このissueで実行を始めているので、開いたままにします。残りの作業が無ければ、閉じてください。",

	progressTitle:    "実行の進捗",
	toolSep:          "・",
	purposeSep:       " ｜ ",
	noTools:          "ツールなし",
	progressWithheld: "（秘密情報を含むように見えるため、この行を伏せました）",
	hours:            "%d時間%d分",
	minutes:          "%d分",

	shotsNext:     "スクリーンショットは次のコメントにあります。",
	shotsTitle:    "スクリーンショット",
	shotsSkipped:  "付けなかったファイル",
	shotsTooLarge: "%d MBより大きい",
	shotsTooMany:  "%d枚を超えた",
	shotsNotImage: ".png・.jpg・.jpeg・.webpのどれでもない",
	shotsFailed:   "画像を付けられませんでした：%s",
	shotsNoAttach: "このフォージには画像を付ける手段がありません",
}

// when is the time t as the agent's comments name it: local time, to the minute, with the zone.
func (texts) when(t time.Time) string { return t.Local().Format("2006-01-02 15:04 MST") }

func textsFor(lang string) texts {
	if lang == "ja" {
		return japanese
	}
	return english
}

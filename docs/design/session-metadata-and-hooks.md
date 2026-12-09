# 設計: セッションメタデータと終了後フック

- 作成: 2026-12-09
- 状態: フェーズ 1〜3 実装済み
- 目的: チームで kuroko を使うとき、別々の端末・別々の接続（SSH / シリアル）で取った記録を同じ案件に結び付け、共有先へ自動で届けられるようにする。

## 1. 範囲

| 含む | 含まない |
|---|---|
| ヘッダーへ `Session` / `Operator` / `Case` を追加 | `Format` 行（読み取り側は未知の行を無視するため不要。互換性のない変更をするときに導入する） |
| `--case` / `KUROKO_CASE` の受け付け | `Version`、`Asset`（不要と判断） |
| 一覧・通知・フックへのメタデータ表示 | ランチャーでの案件番号入力（聞かない） |
| `post_session` フック（同期・バックグラウンド） | 転送先ごとの組み込み実装（S3, Jira 等はフックのスクリプト側で扱う） |
| `logs` / `grep` の `--case` 絞り込み | 開始前フック（`pre_session`） |

## 2. セッションメタデータ

### 2.1 ヘッダー

```
# kuroko session log
# Started : 2026-12-09T02:14:33.120+09:00
# Command : screen /dev/ttyUSB0 115200
# Target  : /dev/ttyUSB0
# Session : 01JF3K8Q7V2M9X4T6N0B5C1D2E
# Operator: tanaka@noc-pc-07
# Case    : INC-482
# --------------------------------------------------------------------
```

- 既存 4 行の順序と書式は変えない。新しい行は `Target` の後に追加する。
- `Case` は指定されたときだけ書く。`Session` と `Operator` は常に書く。
- 旧ログ（新しい行が無い）はそのまま読める。新しい行は `logstore.parseHeader` の `switch` に追加し、`Summary` に `SessionID` / `Operator` / `Case` を持たせる。
- 古い kuroko は未知のキーを無視するので、新しいログも読める（`read.go` の現行実装で確認済み。テストで固定する）。

### 2.2 各項目

| 項目 | 値 | 取得方法 |
|---|---|---|
| `Session` | ULID（26 文字、時刻順に並ぶ） | 開始時に生成。依存を増やさないよう `crypto/rand` + 時刻で自前生成する（〜30 行） |
| `Operator` | `<ユーザー名>@<ホスト名>` | ユーザー名は `session/target.go` の既存処理を共用、ホスト名は `os.Hostname()`。ホスト名は最初の `.` までに短縮。取れなければ `@` 以降を省く |
| `Case` | 案件番号 | `--case <ID>` > `KUROKO_CASE` > なし |

### 2.3 `Case` の検証（セキュリティ境界・TDD 対象）

ヘッダーは 1 行 1 項目なので、改行や制御文字が入るとヘッダーの偽装やフッターの誤認につながる。

- 許可する文字: `A-Z a-z 0-9 - _ . : /`、長さ 1〜64。
- `--case` が不正: 開始前にエラー終了（明示的な指定なので止める）。
- `KUROKO_CASE` が不正: 警告を出して無視し、セッションは開始する（環境に残った値で作業を止めない）。
- 空文字は「指定なし」。

`--case` は `-d` と同じくコマンド名より前に置く（`splitFlags` で分離）。

### 2.4 表示先

| 場所 | 変更 |
|---|---|
| `kuroko logs` の一覧 | `Case` があれば行に表示し、フィルタの検索対象に `Case` と `Operator` を加える |
| `kuroko view` | ヘッダー表示に含まれる（本文の一部なので追加作業なし） |
| 終了通知 / 開始通知 | `SessionInfo` に `Case` と `SessionID` を追加し、`details()` で表示 |
| `kuroko logs --case <ID>` / `kuroko grep --case <ID>` | ヘッダーの `Case` が一致するログだけを対象にする。`grep` はヘッダーを読んでから本文を検索する |

## 3. 終了後フック（`post_session`）

### 3.1 設定

```json
{
  "hooks": {
    "post_session": {
      "command": ["/Users/tanaka/.kuroko/hooks/upload.sh", "--verbose"],
      "mode": "async",
      "timeout_sec": 600
    }
  }
}
```

| キー | 型 | 既定値 | 説明 |
|---|---|---|---|
| `command` | `[]string` | `[]` | 実行するコマンドと引数。空なら無効。シェルを通さず `exec` する |
| `mode` | `string` | `"sync"` | `sync`: 終了処理の中で待つ ／ `async`: 切り離して実行し、kuroko はすぐ終わる |
| `timeout_sec` | `int` | sync: `30` / async: `600` | 超えたらフックのプロセスグループを停止する。`0` は既定値を使う |

- 設定ファイルでのみ指定できる。環境変数やフラグでは指定できない（任意コマンドの差し込み口を増やさない）。
- `command[0]` は絶対パスか `~/` 始まりを推奨。相対名は `PATH` から探す。
- `kuroko config check` で、実行ファイルの存在と実行権限、`mode` の値を検証する。

### 3.2 実行位置

`session.finishLog` の順序を次のようにする。

```
ログを閉じる → 圧縮 → 終了通知 → [フック] → ローテーション → 完了メッセージ
```

- 圧縮の後: 最終的なパス（`.log` または `.log.gz`）を渡せる。
- ローテーションの前: 転送前にログが削除されないようにする（3.5 参照）。
- ラップ実行（`kuroko <cmd>`）でのみ実行する。`view` などのサブコマンドでは実行しない。

### 3.3 フックへ渡す情報

kuroko 自身の環境変数（Jira のトークンなど、フックが必要とするもの）を引き継いだうえで、次を追加する。

| 変数 | 例 |
|---|---|
| `KUROKO_LOG_PATH` | `/Users/tanaka/.kuroko/logs/ssh/edge01/20261209_021433_ssh_edge01.log.gz` |
| `KUROKO_SESSION_ID` | `01JF3K8Q7V2M9X4T6N0B5C1D2E` |
| `KUROKO_CASE` | `INC-482`（無ければ空） |
| `KUROKO_OPERATOR` | `tanaka@noc-pc-07` |
| `KUROKO_COMMAND` | `ssh`（コマンド名のみ。引数は渡さない） |
| `KUROKO_TARGET` | `edge01` |
| `KUROKO_EXIT_CODE` | `0` |
| `KUROKO_LOG_INCOMPLETE` | `0` / `1`（ログの書き込みかクローズに失敗した） |
| `KUROKO_DURATION_SEC` | `1834` |
| `KUROKO_HOOK_MODE` | `sync` / `async` |

- 標準入力は `/dev/null`。
- kuroko の設定にある Webhook URL は渡さない。
- 作業ディレクトリは `KUROKO_LOG_PATH` のあるディレクトリ。

### 3.4 同期実行（`sync`）

- 端末を raw モードから戻した後に実行する。標準出力と標準エラーは端末に表示し、同時に結果を `hooks.log`（3.6）に記録する。
- フックは `Setpgid` で独立したプロセスグループにし、タイムアウトしたら SIGTERM を送る。5 秒経っても残っていれば SIGKILL を送る。
- フックが失敗したら `[kuroko] post_session hook failed: exit 1 (see ~/.kuroko/hooks.log)` と警告する。kuroko の終了コードは、ラップしたコマンドのものを変えない。
- **端末が閉じられた（SIGHUP で終了処理に入った）場合は `async` に切り替える。** 出力先が無く、待つ意味が無いため。

### 3.5 バックグラウンド実行（`async`）

kuroko は `os.Exit` で終わるので、フックを直接 `exec` して放置すると、タイムアウトの管理や結果の記録をする主体がいなくなる。そこで、内部サブコマンドの監督プロセスを挟む。

```
kuroko (ラップ実行)
  └─ fork/exec: kuroko __hook-run   ← Setsid で端末から切り離す
        └─ exec: upload.sh          ← Setpgid、タイムアウト管理の対象
```

1. kuroko 本体は、ログファイルを開いて `flock(LOCK_SH)` を取る。その fd を `ExtraFiles` で監督プロセスに渡す。
2. フックの情報（3.3 の内容と `timeout_sec`）は環境変数で監督プロセスに渡す。`__hook-run` は引数を取らない。
3. 監督プロセスを `Setsid` で起動し、標準入出力を `/dev/null` にする。kuroko 本体は `Process.Release()` して待たない。
4. kuroko 本体はそのままローテーションへ進み、終了する。
5. 監督プロセスがフックを実行する。タイムアウト時の停止は sync と同じ。標準出力と標準エラーは末尾 4 KiB まで保持し、結果と一緒に `hooks.log` に書く。
6. フックが終わると監督プロセスが終了し、渡された fd が閉じてロックも外れる。

**ローテーションとの関係:** `removeRotationCandidate` は `LOCK_EX|LOCK_NB` が取れないファイルを削除しない（既存の挙動）。1 で取った共有ロックは fd ごと監督プロセスに引き継がれる。そのため、kuroko 本体が終了してもフックが終わるまでロックが残り、転送中のログは削除されない。ロックは起動前に取るので、起動とローテーションの間に競合は生じない。

**失敗の知らせ方:** バックグラウンドでは失敗がその場で見えない。そこで、監督プロセスは失敗時に `~/.kuroko/hooks.failed` に 1 行（時刻・Session ID・終了コード）を追記する。次に kuroko がセッションを開始するとき、このファイルがあれば `[kuroko] 2 post_session hook(s) failed since last run → ~/.kuroko/hooks.log` と一度だけ警告し、ファイルを削除する。

`__hook-run` は `__complete` と同じく、補完やヘルプには出さない。

### 3.6 結果の記録（`~/.kuroko/hooks.log`）

1 回の実行につき 1 行の JSON を書く（sync / async 共通）。

```json
{"time":"2026-12-09T02:45:10+09:00","session":"01JF3K…","mode":"async","exit":0,"timed_out":false,"duration_ms":1840,"output_tail":"uploaded INC-482/…"}
```

- 置き場所は `log_dir` の外（`~/.kuroko/`）。`grep` やローテーションの対象にしない。
- `O_APPEND` で 1 行ずつ書く。セッションが同時に終わっても行は混ざらない。
- 1 MiB を超えたら `hooks.log.1` に改名して新しく始める（1 世代だけ保持）。
- 権限は `0600`。`output_tail` にはフックの出力が入るため。

### 3.7 想定する利用例（README / 利用ガイドに載せる）

- 共有 NAS へ案件別にコピー（`cp` / `rsync`）
- S3 / GCS / Azure Blob / R2 へアップロード、または rclone で Google Drive・SharePoint など
- `KUROKO_CASE` を課題キーとして Jira / ServiceNow のチケットに添付
- 外部に送る場合は `redaction.enabled: true` を推奨する、と明記する

## 4. 変更するファイル（見込み）

| パッケージ | 変更 |
|---|---|
| `internal/logstore/format.go`, `read.go` | ヘッダーの新項目の書き出しと読み取り、`Summary` の拡張 |
| `internal/logger/` | ヘッダー生成時に新項目を渡す |
| `internal/session/` | Session ID と Operator の生成、`finishLog` にフック呼び出しを追加、SIGHUP 時の async 切替、起動時の `hooks.failed` の警告 |
| `internal/hook/`（新規） | 設定から実行情報を組み立てる、sync 実行、監督プロセス本体、`hooks.log` の書き込みとローテーション |
| `internal/config/` | `HooksConfig` の追加と検証、`config check` への反映 |
| `internal/notifier/` | `SessionInfo` に `Case` / `SessionID` を追加 |
| `internal/viewer/` | 一覧への `Case` 表示、`--case` 絞り込み |
| `internal/logsearch/` | `--case` 絞り込み |
| `cmd/kuroko/` | `--case` フラグ、`__hook-run` サブコマンド、`logs` / `grep` の `--case`、ヘルプと補完 |
| `docs/usage.md`, `README.md` | 設定項目一覧、フックの例、チーム向けの注意 |

## 5. テスト方針

- **TDD（コア）:** `Case` の検証（2.3）、フックのタイムアウトとプロセスグループ停止、async でのロックの引き継ぎ（フック実行中にローテーションしても対象ログが消えないこと）。
- **同時生成:** ヘッダーの書き出しと読み取り（旧ログ・新ログの双方）、環境変数の組み立て、`hooks.log` のローテーション、表示系、設定の検証。
- 統合テスト: テスト用のフックスクリプト（`t.TempDir()` に生成）で sync / async を実際に走らせ、`hooks.log` と `hooks.failed` の内容を確認する。async の完了は `hooks.log` の行の出現をポーリングして待つ。

## 6. 実装の順序

1. メタデータ（2.1〜2.3）と通知への表示 — 単独でリリースできる
2. フックの sync 実行と `hooks.log`
3. フックの async 実行（監督プロセス、ロックの引き継ぎ、失敗の知らせ）
4. `logs` / `grep` の `--case` 絞り込み

## 7. 未決事項

- 監督プロセスのタイムアウト中にマシンがスリープした場合の扱い（壁時計で計るか、単調時計で計るか）。実装時に `time.Timer`（単調時計）で計り、スリープ中は数えない方針で進める予定。

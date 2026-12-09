# kuroko 利用ガイド

インストールと最初の記録は [README](../README.md) を参照してください。

## セッションを記録する

```bash
kuroko ssh -p 2222 user@hostname
kuroko screen /dev/ttyUSB0 115200
kuroko bash
kuroko -d ~/work/logs ssh user@hostname
kuroko --case INC-482 ssh user@hostname
```

実行するコマンドは PATH から呼び出せる状態にしておきます。`-d`（`--log-dir`）と `--case` はコマンド名の前に置きます。標準入力が端末以外の場合は、実行するコマンドを明示してください。

案件番号は `--case <ID>` で指定します。省略時や空文字の場合は環境変数 `KUROKO_CASE` を使います。使用できるのは半角英数字と `- _ . : /` の各記号で、長さは 1〜64 文字です。フラグの値が不正なら記録を開始せず、環境変数の値が不正なら警告を出して案件番号なしで続行します。

ログのヘッダーには `# Session :`（ULID）と `# Operator:`（ローカルユーザー名と短いホスト名）が入り、案件番号があるときだけ `# Case    :` が加わります。`kuroko logs` の一覧では案件番号を表示し、`/` で案件番号や作業者を検索できます。

終了時にはログの保存先・終了コード・所要時間と、ビューアで開くコマンドを標準エラー出力に表示します。開始時のバナーには SSH / screen の接続先や実行するコマンド名が表示されます。

### 対話型の接続ランチャー

引数なしで起動すると接続先を選べます。`kuroko -d ~/work/logs` のように保存先だけを指定することもできます。

- **SSH** は `~/.ssh/config` と `Include` 先にある具体的な `Host` エイリアスを一覧に表示し、選択中の設定とファイル位置をプレビューします。接続時の設定評価は SSH が行います。
- **screen** は macOS の `/dev/tty.usb*`、Linux の `/dev/ttyUSB*`・`/dev/ttyACM*` を一覧に表示します。該当する機器がなければ、起動時は SSH のホスト選択に進みます。通信速度の既定値は `115200` です。

文字を入力して候補をあいまい検索し、矢印キーで移動、Enter で確定します。`Ctrl+U` で検索をクリア、`Ctrl+N` で手入力、`Ctrl+B` で戻る、`Ctrl+C` で中止します。プレビューは PageUp / PageDown でスクロールできます。

## ログの閲覧と活用

基本コマンドとビューアのキー操作は README に掲載しています。[ログの閲覧と活用](../README.md#ログの閲覧と活用)

### 横断検索と行番号

`kuroko grep` は Go の正規表現（RE2）を使い、`<相対パス>:<行番号>:<行>` を出力します。`-i` は大文字・小文字を区別せず、`-l` は一致したファイル名だけを出力します。終了コードは一致ありで `0`、一致なしで `1`、読み込み失敗などのエラーで `2` です。

`--case <案件番号>` を付けると、ログヘッダーの `Case` が完全一致（大文字・小文字を区別）するログだけを検索します。`Case` を記録していない旧ログは対象外です。`-l` や `--open` とも組み合わせられ、終了コードの意味は変わりません。案件番号が空または不正な場合はエラー（終了コード `2`）です。

`kuroko logs --case INC-482` は、同じ条件で絞り込んだ状態でログ一覧を開きます。一致するログが無いときはメッセージを表示して終了コード `1` で終了します。`--info` とは併用できません。

`--open` は対話端末で使います。一致が 1 件なら直接開き、複数なら候補（先頭 10,000 件まで）から選びます。候補一覧では矢印キー・`j` / `k`・PageUp / PageDown・`g` / `G`・マウスホイールで移動し、Enter または選択行の再クリックで開きます。`-l` と組み合わせるとエラーになります。

`kuroko view --last --line 120` のように行番号を指定すると、該当するコマンドやセッション全体を開いて行を強調します。行番号はヘッダー・フッターや内部のメタデータ行を含め、元のログ（gzip は展開後）の先頭から数えます。`--follow` を使う場合は行番号を省略します。

### 記録中のログを追従する

`view --follow`（`-f`）は既存のログを出力してから追記を表示し、セッションが終了するか `Ctrl+C` を押すと終了します。終了済みのログや gzip 圧縮ログは全文を出力して終了します。記録中は、カーソル移動による再描画を処理するため、直近のおよそ 1 画面分の書き出しを保留します。

### テキストへ書き出す

ビューアで `e` を押すと、作業ディレクトリに `ログ名_command-001.txt` または `ログ名_session.txt` を作成します。同名ファイルがあれば連番を付けます。

CLI では `kuroko export session.log --command 2` のように、タイムラインの番号（1 始まり）でコマンドを指定できます。`--command` を省略するとセッション全体、`-o` を省略すると標準出力に書き出します。出力ファイルは権限 `0600` で新規作成し、`-o` で既存ファイルを指定するとエラーになります。

### コマンドの検出

一般的なシェルや Cisco / Arista / Juniper などのネットワーク機器のプロンプトから、タイムラインに載せるコマンドを検出します。たとえば `Router#show version` や `user@junos> show route` に対応します。

独自のプロンプトを使う場合は、OSC 133 の境界マークでプロンプトとコマンドを区別できます。fish 4.0 以降では標準で出力します。bash / zsh ではプロンプト設定より後に、利用するシェルに対応する行を追加します。SSH 先のシェルで使う場合は接続先で設定します。

```bash
# ~/.bashrc
PS1='\[\e]133;A\a\]'"$PS1"'\[\e]133;B\a\]'
```

```zsh
# ~/.zshrc
PROMPT=$'%{\e]133;A\a%}'"$PROMPT"$'%{\e]133;B\a%}'
```

## 設定

設定を変える場合は `~/.kuroko/config.json` を作成します。`kuroko config check` で現在の設定とキー名などの警告を確認できます。Webhook URL は設定の有無だけを表示します。警告や読み込みエラーがあれば終了コードは `1` です。

### 設定項目一覧

| キー | 型 | 既定値 | 説明 |
|------|----|--------|------|
| `log_dir` | `string` | `~/.kuroko/logs` | ログの保存先ディレクトリ。`--log-dir` / `KUROKO_LOG_DIR` で上書き可能 |
| `storage.compress_on_close` | `bool` | `false` | セッション終了時にログを gzip 圧縮するかどうか |
| `storage.compress_threshold_mb` | `int` | `0` | 圧縮対象とする最小サイズ（MiB）。`0` のときはサイズにかかわらず圧縮 |
| `storage.rotation.enabled` | `bool` | `false` | 古いログの自動削除（ローテーション）を有効にするかどうか |
| `storage.rotation.max_age_days` | `int` | `30` | ログの保存日数上限（日）。超過分を削除。`0` で日数条件を無効化 |
| `storage.rotation.max_total_size_mb` | `int` | `1024` | ログの総容量上限（MiB）。超過分を古い順に削除。`0` で容量条件を無効化 |
| `redaction.enabled` | `bool` | `false` | 保存前に認証情報（API キー、トークン、秘密鍵など）を伏せ字にするかどうか |
| `banner.enabled` | `bool` | `true` | セッション開始時に接続先バナーを標準エラー出力へ表示するかどうか |
| `banner.rules` | `array` | `[]` | 接続先に応じて強調バナーを表示するルール一覧（最初に一致したルールを適用） |
| `banner.rules[].match` | `string` | `""` | 接続先名・解決済みホスト名に対する部分一致文字列（大文字・小文字を区別しない） |
| `banner.rules[].label` | `string` | `""` | バナー内に `[LABEL]` 形式で表示するラベル名 |
| `banner.rules[].color` | `string` | `""` | バナーの表示色（`red` / `yellow` / `green` / `cyan` / `blue` / `magenta`） |
| `notifier.type` | `string` | `"none"` | 通知先の種類（`none` / `discord` / `slack`）。`KUROKO_NOTIFIER` で上書き可能 |
| `notifier.webhook_url` | `string` | `""` | Discord / Slack の Webhook URL。`KUROKO_WEBHOOK_URL` で上書き可能 |
| `notifier.include_args` | `bool` | `false` | 通知にコマンド引数と接続先ログインユーザーを含めるかどうか。`KUROKO_NOTIFIER_INCLUDE_ARGS` で上書き可能 |
| `notifier.include_log` | `bool` | `false` | 終了通知にログ内容（Discord は添付、Slack は末尾抜粋）を含めるかどうか。`KUROKO_NOTIFIER_INCLUDE_LOG` で上書き可能 |
| `hooks.post_session.command` | `string[]` | `[]` | 終了後に実行するコマンドと引数。空なら無効。先頭の要素には絶対パス・`~/` からのパス・`PATH` 上の実行ファイル名を指定できる |
| `hooks.post_session.mode` | `string` | `"sync"` | `sync` はフックの終了を待ってからローテーションに進む。`async` は kuroko の終了を待たずバックグラウンドで実行する |
| `hooks.post_session.timeout_sec` | `int` | `30`（`async` は `600`） | 実行時間の上限（秒）。`0` は既定値。超過時はプロセスグループに SIGTERM を送り、5 秒後も残っていれば SIGKILL で停止する |

### 保存先と保管

ログの保存先は `--log-dir`、`KUROKO_LOG_DIR`、設定ファイルの `log_dir`、既定値の順に優先します。既定の保存先は `~/.kuroko/logs/` です。配下に `ssh/<host>/`、`screen/<device>/`、`bash/` などのフォルダを作り、ファイル名に開始日時を付けます。ディレクトリは `0700`、ログは `0600` で新規作成されます。

次の例では、セッション終了時に 1 MiB 以上のログを gzip 圧縮し、30 日を超えたログや総容量 1,024 MiB を超過した分を古い順に削除します。

```json
{
  "storage": {
    "compress_on_close": true,
    "compress_threshold_mb": 1,
    "rotation": {
      "enabled": true,
      "max_age_days": 30,
      "max_total_size_mb": 1024
    }
  }
}
```

圧縮とローテーションは既定で無効です。`compress_threshold_mb` が `0` の場合はサイズにかかわらず圧縮し、`max_age_days` または `max_total_size_mb` が `0` の場合は、その条件での削除を無効にします。

### マスキングと接続先バナー

```json
{
  "redaction": { "enabled": true },
  "banner": {
    "enabled": true,
    "rules": [
      { "match": "prod", "label": "PRODUCTION", "color": "red" }
    ]
  }
}
```

`redaction.enabled` は既定で無効です。有効にすると、保存前に AWS キー、Bearer トークン、SQL の `IDENTIFIED BY '...'` のパスワード、PEM 形式の秘密鍵など、検出した認証情報を伏せ字にします。有効な間は `KUROKO_RAW_DEBUG=1` を指定しても、加工前の `.raw` は作成されません。

バナーは既定で有効です。`banner.rules` の `match` に接続先名が部分一致すると、ラベルと色を表示します。大文字・小文字は区別せず、色は `red`、`yellow`、`green`、`cyan`、`blue`、`magenta` から選べます。

### Discord / Slack 通知

通知は既定で無効です。`notifier.type` に `discord` または `slack` を設定し、対応する Webhook URL を指定します。

```json
{
  "notifier": {
    "type": "discord",
    "webhook_url": "https://discord.com/api/webhooks/...",
    "include_args": false,
    "include_log": false
  }
}
```

有効にすると、開始時にコマンド名、終了時にコマンド名・終了状態・所要時間・ログファイル名を通知します。開始時と終了時の両方に、接続先（ssh の Host エイリアスや screen のデバイス名）、アドレス（ssh_config で解決した HostName）、kuroko を起動したローカルのユーザー名も載せます。`include_args` を有効にすると開始時と終了時にコマンドラインと接続先のログインユーザーも送信します。`include_log` を有効にすると、終了時に Discord にはテキストを添付（8 MiB を超える場合は末尾 8 MiB）、Slack には末尾 2,500 バイトを送ります。圧縮ログは展開され、外部に送るログとコマンドは常にマスキングされます。

環境変数の `KUROKO_NOTIFIER`、`KUROKO_WEBHOOK_URL`、`KUROKO_NOTIFIER_INCLUDE_ARGS`、`KUROKO_NOTIFIER_INCLUDE_LOG` でそれぞれ上書きできます。通知を無効にするタイプは `none` です。

### 終了後のフックでログを NAS にコピーする

`~/.kuroko/config.json` に次の設定を加えると、セッションの終了通知後、古いログを削除する前にスクリプトを実行します。各引数はシェルを介さずに渡します。作業ディレクトリはログのあるディレクトリで、標準入力は `/dev/null` です。

```json
{
  "hooks": {
    "post_session": { "command": ["~/.kuroko/hooks/copy-to-nas.sh"] }
  }
}
```

次の例を `~/.kuroko/hooks/copy-to-nas.sh` に保存し、`chmod 700 ~/.kuroko/hooks/copy-to-nas.sh` で実行権限を付けます。共有先の `/Volumes/team-nas/kuroko` は事前に用意してください。外部とログを共有する場合は `redaction.enabled` を有効にすることを推奨します。

```sh
#!/bin/sh
set -eu
[ -n "$KUROKO_CASE" ] || exit 0
share=/Volumes/team-nas/kuroko
[ -d "$share" ] || { echo "共有先が見つかりません: $share" >&2; exit 1; }
# 案件番号に / や .. が含まれても、共有先直下の一つのディレクトリに収める。
name=$(printf '%s' "$KUROKO_CASE" | tr '/' '+')
dest="$share/case-$name"
mkdir -p "$dest"
cp "$KUROKO_LOG_PATH" "$dest/$KUROKO_SESSION_ID-${KUROKO_LOG_PATH##*/}"
```

フックは起動元の環境を引き継ぎます。通知用の Webhook URL は渡しません。次の変数には今回のセッションの値を設定します。

| 変数 | 値 |
|------|----|
| `KUROKO_LOG_PATH` | 保存したログの絶対パス。圧縮後は `.log.gz` |
| `KUROKO_SESSION_ID` | ログヘッダーのセッション ID |
| `KUROKO_CASE` | 案件番号。指定がなければ空 |
| `KUROKO_OPERATOR` | ログヘッダーの作業者名 |
| `KUROKO_COMMAND` | ラップしたコマンドのファイル名（引数を除く） |
| `KUROKO_TARGET` | 通知に使う接続先名（例：`admin@edge01` の場合は `edge01`）。接続先名が空ならログヘッダーの接続先 |
| `KUROKO_EXIT_CODE` | ラップしたコマンドの終了コード |
| `KUROKO_LOG_INCOMPLETE` | ログの書き込みまたはクローズに失敗したら `1`、正常なら `0` |
| `KUROKO_DURATION_SEC` | セッションの所要時間（秒） |
| `KUROKO_HOOK_MODE` | `sync` または `async` |

フックの標準出力と標準エラーは端末に表示します。実行結果と出力末尾の 4 KiB は `~/.kuroko/hooks.log` に 1 回 1 行の JSON で記録します。フックが失敗すると警告が表示され、kuroko はラップしたコマンドの終了コードを返します。

フックの実行中に `Ctrl+C` を押すと、フックのプロセスグループを停止し、実行結果に `"canceled": true` を記録します。

### バックグラウンド実行（`async`）

`"mode": "async"` を指定すると、kuroko はフックの完了を待たずに終了します。フックは端末から切り離した内部プロセス（`kuroko __hook-run`）が実行し、標準入出力は破棄されます。タイムアウトの既定は `sync` が 30 秒、`async` が 600 秒です（`timeout_sec` で変更できます）。結果は `sync` と同じく `~/.kuroko/hooks.log` に `"mode": "async"` で記録します。

フック実行中のログはローテーションで削除されません。フックが終わると削除の対象に戻ります。

バックグラウンドの失敗は、その場では見えません。失敗（終了コードが 0 以外、タイムアウト、中断、起動失敗）すると `~/.kuroko/hooks.failed` に 1 行追記します。次にセッションを開始したとき、次の警告を一度だけ表示してこのファイルを削除します。

```
[kuroko] 2 post_session hook(s) failed since last run → ~/.kuroko/hooks.log
```

`sync` でも、端末が閉じられて（SIGHUP で）セッションが終了した場合は、出力先が無いため自動的に `async` に切り替えて実行します。

## 旧ログと設定の移行

旧バージョンを含め、記録中のセッションを終了してから実行します。

```bash
kuroko migrate
```

旧設定の `~/.config/kuroko/config.json` と、設定されている旧ログ保存先を `~/.kuroko/` に移します。旧標準の `~/.config/kuroko/logs/` にログがあればそれも移行します。主な移行元を指定する場合は `kuroko migrate --from /absolute/log/directory` を使います。

ログは接続先ごとに分類し、分類できないログは `unclassified/` に保存します。同名で内容の異なるログは別名で保存します。設定の `log_dir` は新しい保存先に更新し、ほかの設定項目は保持します。

コピー先を SHA-256 で検証し、削除直前に照合できた元ファイルだけを削除します。設定の衝突、壊れた圧縮ログ、使用中のファイルが見つかると停止します。中断後に再実行すると、内容が一致するコピー済みファイルを再利用します。

## シェル補完とソースビルド

補完を有効にすると、サブコマンド、オプション、ログファイル名、SSH の接続先などを TAB で入力できます。

```bash
# bash の現在のセッション。毎回読み込むには ~/.bashrc に追加
eval "$(kuroko completion bash)"
```

```zsh
# zsh。~/.zshrc の compinit より後に追加
eval "$(kuroko completion zsh)"
```

```fish
# fish の現在のセッション
kuroko completion fish | source

# 次回以降も有効化
mkdir -p ~/.config/fish/completions
kuroko completion fish > ~/.config/fish/completions/kuroko.fish
```

ソースを取得してビルドする手順は README を参照してください。[ソースからビルドしてインストール](../README.md#ソースからビルドしてインストール)

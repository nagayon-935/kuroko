<p align="center">
  <img src="assets/icon.png" alt="kuroko" width="128" height="128">
</p>

<h1 align="center">kuroko</h1>

<p align="center">
  <a href="https://github.com/nagayon-935/kuroko/actions/workflows/ci.yml"><img src="https://github.com/nagayon-935/kuroko/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://coveralls.io/github/nagayon-935/kuroko?branch=main"><img src="https://coveralls.io/repos/github/nagayon-935/kuroko/badge.svg?branch=main" alt="Coverage Status"></a>
  <a href="https://github.com/nagayon-935/kuroko/releases"><img src="https://img.shields.io/github/v/release/nagayon-935/kuroko" alt="Release"></a>
</p>

**kuroko** は、SSH 接続やシリアルコンソール、シェルでの作業をテキストログに残す CLI ツールです。
普段のコマンドの先頭に `kuroko` を付けると、端末を操作しながら出力を記録できます。

## 主な機能

| 機能 | 使い方 |
|------|--------|
| セッションの記録 | `kuroko ssh user@host` や `kuroko screen /dev/ttyUSB0 115200` で接続し、ホストやデバイスごとにログを自動保存 |
| 接続先の選択 | 引数なしの `kuroko` で SSH 設定のホストや USB シリアル機器を絞り込み、接続先を選択 |
| ログの閲覧と活用 | コマンド単位の閲覧、横断検索、追従、テキストへの書き出し。ネットワーク機器のプロンプトにも対応 |
| 保存と通知の設定 | 認証情報のマスキング、gzip 圧縮、保存期間・容量による整理、Discord / Slack 通知を必要に応じて設定 |
| 案件番号と終了後フック | `--case` で記録に案件番号を付け、セッション終了後に任意のスクリプトでログを NAS・ストレージ・チケットへ届ける |

## インストール

Go を使える環境では `go install` が手軽です。Go を入れていない macOS / Linux では、GitHub Releases のビルド済みバイナリを使えます。

Windows で動作させたい場合は、WSL 上での実行をお願いします。

### Go でインストール

ビルドには Go 1.26 以上が必要です。インストールと更新には同じコマンドを使います。

```bash
go install github.com/nagayon-935/kuroko/cmd/kuroko@latest
```

### ビルド済みバイナリでインストール

macOS / Linux（`amd64` / `arm64`）に対応しています。次のコマンドで最新版の取得・SHA-256 検証を行い、`/usr/local/bin/kuroko` に配置します。

```bash
curl -fsSL https://raw.githubusercontent.com/nagayon-935/kuroko/main/install.sh | sudo sh
```

`sudo` を使わずに `~/.local/bin` へ配置したい場合は `INSTALL_DIR` を指定できます。

```bash
curl -fsSL https://raw.githubusercontent.com/nagayon-935/kuroko/main/install.sh | INSTALL_DIR="$HOME/.local/bin" sh
```

更新するときも同じコマンドを実行します。手動でダウンロードする場合は、[GitHub Releases の最新版](https://github.com/nagayon-935/kuroko/releases/latest) から環境に対応するアーカイブを取得してください。

### ソースからビルドしてインストール

Git、Go 1.26 以上、Make が必要です。`make install` はビルドしたバイナリを `~/.local/bin/kuroko` に配置します。

```bash
git clone https://github.com/nagayon-935/kuroko.git
cd kuroko
make install
```

### PATH の設定と動作確認

ビルド済みバイナリの配置先（`/usr/local/bin`）は通常そのまま `PATH` に含まれているため、追加設定は不要です。

`make install`（配置先 `~/.local/bin`）で導入した場合、zsh / bash では次の1行を `~/.zshrc` または `~/.bashrc` に追加し、端末を開き直します。`go install` で導入した場合は、`$HOME/.local/bin` を `go env GOBIN` で表示されるディレクトリ（空の場合は `go env GOPATH` の `bin`）に置き換えます。

```bash
export PATH="$HOME/.local/bin:$PATH"
```

fish では `fish_add_path "$HOME/.local/bin"` を実行します。最後に `kuroko --version` で確認できます。

## クイックスタート

まずローカルのコマンドで記録と閲覧を試せます。ビューアは `q` で閉じます。

```bash
kuroko echo "hello kuroko"
kuroko view --last
```

SSH やシリアル接続を記録するときも、普段のコマンドの先頭に `kuroko` を付けます。

```bash
kuroko ssh user@hostname
kuroko screen /dev/ttyUSB0 115200
```

端末で `kuroko` だけを実行すると、接続先を選ぶ画面が開きます。

ログの既定の保存先は `~/.kuroko/logs/` です。セッションごとに場所を変える場合は `kuroko -d ~/work/logs ssh user@hostname` を使います。

### エイリアスで普段の接続を記録する

zsh なら `~/.zshrc`、bash なら `~/.bashrc` に使いたいエイリアスを追加し、端末を開き直します。

```bash
alias ssh='kuroko ssh'
alias screen='kuroko screen'
```

以降は普段どおり `ssh user@hostname` や `screen /dev/ttyUSB0 115200` と入力するだけで、kuroko がセッションを記録します。

## ログの閲覧と活用

| コマンド | 動作 |
|----------|------|
| `kuroko logs` | 接続先・開始日時・所要時間・終了結果の一覧を開く |
| `kuroko logs --info` | 保存先・件数・ディスク使用量を接続先別に集計する |
| `kuroko view --last` | 直近のセッションをビューアで開く |
| `kuroko view <logfile>` | 指定したログをビューアで開く |
| `kuroko view --follow --last` | 直近ログの内容を標準出力に流し、追記を待つ |
| `kuroko grep -i 'error\|down'` | 保存先の全ログを正規表現で横断検索する |
| `kuroko grep --open 'error'` | 検索に一致した行をビューアで開く |
| `kuroko logs --case INC-482` | 案件番号が一致するログだけを一覧に表示する |
| `kuroko grep --case INC-482 'down'` | 案件番号が一致するログだけを検索する |
| `kuroko export --last --command 1 -o command.txt` | 直近ログの最初のコマンドと出力を書き出す |

`view` と `export` には、ファイルのパスまたは保存先からの相対パスを指定できます。ファイル名だけで複数のログに一致する場合は、候補の相対パスを案内します。`--last` は記録された開始日時、開始情報のないログは更新日時を使います。閲覧・検索・書き出しは `.log` と `.log.gz` に対応します。

### 一覧とビューアの操作

ログ一覧では矢印キー、`j` / `k`、PageUp / PageDown、`g` / `G`、マウスホイールで移動します。`/` でファイル名・接続先・実行コマンド・終了結果を絞り込み（Esc でキャンセル）、`s` で並び順を切り替えます。クリックで行を選択し、Enter または選択行の再クリックで開きます。

ビューアの左側には検出したコマンドのタイムライン、右側には出力を表示します。初期表示の `Entire session` では接続時のバナーやエラーも含めて全文を確認できます。

| キー | 操作 |
|------|------|
| `Tab`、`h` / `l` | 左右のペインを切り替える |
| 矢印キー、`j` / `k`、マウスホイール | 左ペインではコマンドを選択し、右ペインでは出力をスクロールする |
| PageUp / PageDown、`Ctrl+U` / `Ctrl+D` | アクティブなペインをページ単位で移動・スクロールする |
| `g` / `G`、Home / End | アクティブなペインの先頭・末尾へ移動する |
| `/` | タイムラインのコマンドを絞り込む（Enter で確定、Esc でキャンセル） |
| `f`、`n` / `N` | 出力内を検索し、次または前の一致へ移動する |
| `e` | 選択中の内容をテキストに書き出す |
| `q` / Esc | ビューアや一覧を閉じる |

## ログの保存先と設定

### 保存先とフォルダ構成

既定では `~/.kuroko/logs/` 配下に、コマンドや接続先ごとのディレクトリを作成して保存します（ディレクトリ権限 `0700`、ファイル権限 `0600`）。

```text
~/.kuroko/logs/
├── ssh/<host>/YYYYMMDD_HHMMSS_ssh_<host>.log
├── screen/<device>/YYYYMMDD_HHMMSS_screen_<device>.log
└── bash/YYYYMMDD_HHMMSS_bash.log
```

保存先は次の優先順位で決まります（上が優先）。

| 優先順 | 指定方法 | 例 |
|--------|----------|----|
| 1 | CLI フラグ（`-d` / `--log-dir`） | `kuroko -d ~/work/logs ssh user@host` |
| 2 | 環境変数 | `export KUROKO_LOG_DIR="$HOME/work/logs"` |
| 3 | 設定ファイル（`~/.kuroko/config.json`） | `"log_dir": "/path/to/logs"` |
| 4 | 既定値 | `~/.kuroko/logs/` |

### 設定ファイル（`~/.kuroko/config.json`）

初期状態では設定ファイルなしで動作します。保存先の変更や、gzip 圧縮・ローテーション・認証情報のマスキング・接続先バナー・Discord / Slack 通知を有効にしたい場合は `~/.kuroko/config.json` を作成します（必要な項目だけの記述で構いません）。

```json
{
  "log_dir": "/path/to/logs",
  "storage": {
    "compress_on_close": true,
    "compress_threshold_mb": 1,
    "rotation": {
      "enabled": true,
      "max_age_days": 30,
      "max_total_size_mb": 1024
    }
  },
  "redaction": {
    "enabled": true
  },
  "banner": {
    "enabled": true,
    "rules": [
      { "match": "prod", "label": "PRODUCTION", "color": "red" }
    ]
  },
  "notifier": {
    "type": "discord",
    "webhook_url": "https://discord.com/api/webhooks/..."
  }
}
```

設定を書いたら、次のコマンドで有効な設定値やキー名の誤りを確認できます。

```bash
kuroko config check
```

通知まわりの環境変数や各項目の詳細は [利用ガイドの設定セクション](docs/usage.md#設定) を参照してください。

### 案件番号を付けて記録する

障害対応や作業の単位で記録をまとめたいときは、コマンドの前に `--case` を付けます。案件番号はログのヘッダーに記録され、一覧・検索・通知・フックで使えます。

```bash
kuroko --case INC-482 ssh admin@edge01

# 同じ案件で何度も接続する場合は、環境変数に設定しておくと全接続に付く
export KUROKO_CASE=INC-482
kuroko screen /dev/ttyUSB0 115200
```

使える文字は半角英数字と `- _ . : /`、長さは 64 文字までです。ヘッダーには案件番号のほか、セッション ID と作業者（`ユーザー名@ホスト名`）も自動で記録します。

### セッション終了後にフックを実行する

`hooks.post_session` にコマンドを設定すると、セッションの終了後にそのコマンドを実行します。共有 NAS へのコピー、S3 などへのアップロード、チケットへの添付といった処理を、スクリプトで自由に組み込めます。

```json
{
  "hooks": {
    "post_session": {
      "command": ["~/.kuroko/hooks/copy-to-nas.sh"],
      "mode": "async"
    }
  }
}
```

スクリプトには、ログのパスやセッションの情報が環境変数で渡されます。

```sh
#!/bin/sh
# 案件番号の付いたログだけを、共有 NAS の案件別フォルダにコピーする
set -eu
[ -n "$KUROKO_CASE" ] || exit 0
dest="/Volumes/team-nas/kuroko/case-$(printf '%s' "$KUROKO_CASE" | tr '/' '+')"
mkdir -p "$dest"
cp "$KUROKO_LOG_PATH" "$dest/"
```

| 項目 | 説明 |
|------|------|
| 実行のタイミング | 圧縮と終了通知の後、古いログを削除する前 |
| `mode` | `sync`（既定）は終了を待って結果を端末に表示する。`async` はバックグラウンドで実行し、プロンプトをすぐ返す。端末を閉じた場合は `sync` でも `async` で実行する |
| `timeout_sec` | 実行時間の上限（秒）。既定は `sync` が 30、`async` が 600。超えたフックは停止する |
| 主な環境変数 | `KUROKO_LOG_PATH`、`KUROKO_CASE`、`KUROKO_SESSION_ID`、`KUROKO_OPERATOR`、`KUROKO_TARGET`、`KUROKO_EXIT_CODE`、`KUROKO_LOG_INCOMPLETE` など。Webhook URL は渡さない |
| 実行結果 | `~/.kuroko/hooks.log` に 1 回 1 行の JSON で記録。`async` の失敗は、次にセッションを開始したときに一度だけ警告する |

コマンドはシェルを介さずに実行し、設定ファイルでのみ指定できます。フックが失敗しても、kuroko の終了コードはラップしたコマンドのものから変わりません。ログを外部に送る場合は `redaction.enabled` を有効にしてください。

## 利用ガイド

- [検索・追従・書き出しの詳細](docs/usage.md#ログの閲覧と活用)
- [保存先・圧縮・マスキング・通知の設定](docs/usage.md#設定)
- [終了後フックの環境変数とバックグラウンド実行](docs/usage.md#終了後のフックでログを-nas-にコピーする)
- [旧ログと設定の移行](docs/usage.md#旧ログと設定の移行)
- [シェル補完とソースからのビルド](docs/usage.md#シェル補完とソースビルド)

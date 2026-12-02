# kuroko

[![CI](https://github.com/nagayon-935/kuroko/actions/workflows/ci.yml/badge.svg)](https://github.com/nagayon-935/kuroko/actions/workflows/ci.yml)
[![Coverage Status](https://coveralls.io/repos/github/nagayon-935/kuroko/badge.svg?branch=main)](https://coveralls.io/github/nagayon-935/kuroko?branch=main)
[![Release](https://img.shields.io/github/v/release/nagayon-935/kuroko)](https://github.com/nagayon-935/kuroko/releases)

**kuroko** は、SSH 接続やシリアルコンソール、シェルでの作業をテキストログに残す CLI ツールです。
普段のコマンドの先頭に `kuroko` を付けると、端末を操作しながら出力を記録できます。

## 主な機能

| 機能 | 使い方 |
|------|--------|
| セッションの記録 | `kuroko ssh user@host` や `kuroko screen /dev/ttyUSB0 115200` で接続し、ホストやデバイスごとにログを自動保存 |
| 接続先の選択 | 引数なしの `kuroko` で SSH 設定のホストや USB シリアル機器を絞り込み、接続先を選択 |
| ログの閲覧と活用 | コマンド単位の閲覧、横断検索、追従、テキストへの書き出し。ネットワーク機器のプロンプトにも対応 |
| 保存と通知の設定 | 認証情報のマスキング、gzip 圧縮、保存期間・容量による整理、Discord / Slack 通知を必要に応じて設定 |

## インストール

Go を使える環境では `go install` が手軽です。Go を入れていない macOS / Linux では、GitHub Releases のビルド済みバイナリを使えます。

Windows で動作させたい場合は、WSL 上での実行をお願いします。

### Go でインストール

ビルドには Go 1.26 以上が必要です。インストールと更新には同じコマンドを使います。

```bash
go install github.com/nagayon-935/kuroko/cmd/kuroko@latest
```

### ビルド済みバイナリでインストール

macOS / Linux（`amd64` / `arm64`）に対応しています。次のコマンドで最新版のアーカイブと `checksums.txt` を `curl` で取得し、SHA-256 を検証したうえで `/usr/local/bin/kuroko` に配置します。

```bash
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
esac

TAG=$(curl -fsSL -o /dev/null -w '%{url_effective}' \
  https://github.com/nagayon-935/kuroko/releases/latest | sed 's#.*/##')
FILE="kuroko_${TAG#v}_${OS}_${ARCH}.tar.gz"
BASE="https://github.com/nagayon-935/kuroko/releases/download/${TAG}"

TMP=$(mktemp -d)
curl -fsSL -o "$TMP/$FILE" "$BASE/$FILE" &&
  curl -fsSL -o "$TMP/checksums.txt" "$BASE/checksums.txt" &&
  (
    cd "$TMP" &&
    if command -v sha256sum >/dev/null 2>&1; then
      awk -v f="$FILE" '$2 == f' checksums.txt | sha256sum -c -
    else
      awk -v f="$FILE" '$2 == f' checksums.txt | shasum -a 256 -c -
    fi
  ) &&
  tar -xzf "$TMP/$FILE" -C "$TMP" kuroko &&
  sudo mkdir -p /usr/local/bin &&
  sudo install -m 755 "$TMP/kuroko" /usr/local/bin/kuroko
rm -rf "$TMP"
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

## 利用ガイド

- [検索・追従・書き出しの詳細](docs/usage.md#ログの閲覧と活用)
- [保存先・圧縮・マスキング・通知の設定](docs/usage.md#設定)
- [旧ログと設定の移行](docs/usage.md#旧ログと設定の移行)
- [シェル補完とソースからのビルド](docs/usage.md#シェル補完とソースビルド)

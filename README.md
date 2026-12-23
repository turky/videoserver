# videoserver

PT3 で地デジ・BS を録画するサーバーです。毎日 TS から番組表（EPG）を取得し、Web 画面の番組表をクリックして録画予約できます。

## 必要なもの

- PT3 と pt3_drv（`/dev/pt3video0`〜`3`）
- `recpt1`（B-CAS を使うなら `--b25` 対応のもの）、`pcscd` とカードリーダー
- `epgdump`（JSON 出力に対応したもの）
- Go 1.27 以降、Node.js 22 以降（Web 画面のビルド用。npm は corepack 経由で使う）

## ビルド

```sh
make          # Web 画面をビルドして bin/videoserver を作る
make test     # Go のテストと TypeScript の型チェック
```

## 初回のセットアップ

```sh
bin/videoserver scan          # チャンネルを探して DB に登録（数分）
bin/videoserver epg -local    # 番組表を取得（約5分）
bin/videoserver serve         # http://<このPC>:8080/ を開く
```

チューナーのデバイスや保存先は `config.toml` で設定します。別の設定ファイルを使うときは `-config` で指定します。設定ファイル内の相対パス（`data/`・`recordings/`）は、設定ファイルのあるディレクトリが基準です。

### このPC専用の設定（videoserver_conf.toml）

リポジトリの `config.toml` を書き換えずに設定を変えたいときは、リポジトリの外に `videoserver_conf.toml` を置きます。`config.toml` を読んだあと、次のうち最初に見つかったファイルで上書きします。

1. 環境変数 `VIDEOSERVER_CONF` に書いたパス（任意の場所。指定したのにファイルがなければエラー）
2. `~/.config/videoserver/videoserver_conf.toml`
3. `/etc/videoserver/videoserver_conf.toml`

変えたい項目だけ書けば足ります。`[[tuners]]` や `[[ui.links]]` のような配列は、書いた場合は丸ごと置き換わります（元の要素の項目は引き継ぎません）。相対パスは `videoserver_conf.toml` のある場所が基準です。存在しない項目名を書くとエラーで止まるので、書き間違いに気づけます。

```toml
# ~/.config/videoserver/videoserver_conf.toml の例
[paths]
recording_dir = "/media/disk/video/ts"
encode_dir = "/media/disk/video/mp4"

[server]
listen = "127.0.0.1:8080"
```

読んだファイルは `serve` の起動時のログ（`msg=config files=...`）で確認できます。

## systemd で常駐させる

```sh
make service
sudo cp bin/videoserver.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now videoserver
journalctl -u videoserver -f
```

### メニューのリンク

Web 画面のメニューの右端に、任意のリンクを出せます。既定は「HOME」（`/` へのリンク）です。`videoserver_conf.toml` に `[[ui.links]]` を書くと、既定のリンクは丸ごと置き換わります。

```toml
[[ui.links]]
label = "HOME"
url = "/"

[[ui.links]]
label = "NAS"
url = "http://nas.local/"
new_tab = true     # 新しいタブで開く
```

リンクを何も出さないときは、`[ui]` に `links = []` と書きます。

## nginx などのリバースプロキシの下に置く

`http://<ホスト>/videoserver/` のようにサブパスで公開するときは、`[server] base_path` を設定します（`videoserver_conf.toml` に書けばこのPCだけの設定になります）。

```toml
[server]
listen = "127.0.0.1:8080"    # nginx からだけ受ける
base_path = "/videoserver"
```

nginx は、パスを書き換えずに転送します（`proxy_pass` の URL にパスを付けない）。

```nginx
location /videoserver/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_buffering off;    # 大きな TS / MP4 のダウンロードをそのまま流す
}
```

- `base_path` を設定すると、すべてのページと API が `/videoserver/` の下に移ります。`/` と `/videoserver` は `/videoserver/` に転送されます。
- Web 画面は相対 URL で作ってあるので、`base_path` を変えても作り直す必要はありません。
- 認証はないので、外部に公開するなら nginx 側で `auth_basic` などを設定してください。

## 動作

- **番組表の取得**: 毎日 `[epg] daily_at`（既定 04:00）に、地デジは物理チャンネルごとに 60 秒、BS は 2 つのトランスポンダを 240 秒ずつ受信します。起動時に前回の取得が失敗していたり 24 時間以上経っていたりすると、1 分後に取得します。
- **チューナーの優先順位**: 録画は番組表の取得より優先です。番組表の取得中に録画が始まると取得を中断してチューナーを譲り、空いてから取り直します。
- **番組検索**: メニューの「検索」で、これから放送される番組（約1週間分）を探せます。
  - キーワードはタイトルと概要から探します。「番組詳細も検索」にすると、出演者などの詳細も対象にします。
  - 全角・半角、大文字・小文字、ひらがな・カタカナは区別しません。スペースで区切ると AND、`-語` でその語を含む番組を除外、`"..."` で語順どおりに探します。
  - タイトルに付いた【字】【再】【新】【終】【解】などの記号をタグとして、またジャンルで絞り込めます。タグを複数選ぶと、すべてを持つ番組だけになります。各タグとジャンルには、選んだときの件数を表示します。
  - 条件は URL（`#/search?q=...`）に入るので、ブックマークしておけます。
- **キーワード録画**: 検索の条件に合う番組を自動で予約します。
  - 検索画面で条件を決めて「この条件でキーワード録画」を押すと登録し、その場で合う番組を予約します。メニューの「キーワード録画」で一覧・有効/無効の切り替え・削除ができます。「編集」は検索画面で開くので、予約される番組を見ながら条件を変えられます。
  - 番組表を取得するたびと、サーバーの起動時に、新しく載った番組を予約します。
  - 一度でも予約したことのある番組（手動の予約、録画済み、取り消した予約）は、また予約しません。要らない回は予約一覧で取り消せば、それきりです。
  - 条件を変えたり無効にしたりすると、合わなくなった予約のうち、まだ始まっていないものを取り消します。キーワード録画を削除したときも同じです（録画中のものは続けます）。
  - 除外の語（`-語`）だけの条件は、ほとんどの番組に合ってしまうので登録できません。
- **時間変更への追従**: 番組表の取得のたびに、予約の開始・終了時刻を番組の最新の時刻に合わせます。録画中の番組が延長されれば、録画の終了も延びます。
- **録画の再開**:
  - recpt1 が途中で終わった場合（受信不良など）は、終了時刻まで同じファイルに追記で録り直します。
  - サーバーが停止・再起動した場合は、まだ終わっていない番組の続きを別のファイルに録ります。
- **空き容量**: 録画先の空きが `[record] min_free_gb` 未満なら録画を始めません。録画中に `stop_free_gb` 未満になったら録画を止めます。
- **MP4 へのエンコード**:
  - 録画一覧の「エンコード」で MP4 を作ります（ffmpeg / libx264 veryfast / CRF 23）。
  - 保存先は `[paths] encode_dir` で指定します。空なら TS と同じ場所に作ります。ディレクトリがなければ作ります。
  - 一度に1件ずつ順に処理し、ffmpeg は nice 10 で動かすので録画の邪魔をしません。
  - エンコード済みの TS には「エンコード済」と表示し、「削除」で TS だけを消して MP4 を残せます。
  - サーバーが止まって中断したエンコードは、次の起動でやり直します。
  - ffmpeg の引数は `config.toml` の `[encode]` で変えられます。
- **競合**: 同じ時間帯の予約がチューナーの数を超えると、番組表と予約一覧で警告します。予約は受け付けますが、チューナーが空かない分は録画が始まりません。

## 注意

- **認証はありません**: `[server] listen = ":8080"` では、LAN 内の誰でも予約・取り消し・ダウンロード・削除ができます。このPCだけで使うなら `127.0.0.1:8080` にしてください。
- **録画ファイルは自動では削除しません**: 不要な録画は録画一覧の「削除」で消してください。チェックを付けて「選択した N 件を削除」でまとめて消せます。

## 開発

```sh
bin/videoserver serve   # API (:8080)
make dev                # Vite の開発サーバー (http://localhost:5173、/api は :8080 に転送)
```

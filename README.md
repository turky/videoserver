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

## systemd で常駐させる

```sh
make service
sudo cp bin/videoserver.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now videoserver
journalctl -u videoserver -f
```

## 動作

- **番組表の取得**: 毎日 `[epg] daily_at`（既定 04:00）に、地デジは物理チャンネルごとに 60 秒、BS は 2 つのトランスポンダを 240 秒ずつ受信します。起動時に前回の取得が失敗していたり 24 時間以上経っていたりすると、1 分後に取得します。
- **チューナーの優先順位**: 録画は番組表の取得より優先です。番組表の取得中に録画が始まると取得を中断してチューナーを譲り、空いてから取り直します。
- **時間変更への追従**: 番組表の取得のたびに、予約の開始・終了時刻を番組の最新の時刻に合わせます。録画中の番組が延長されれば、録画の終了も延びます。
- **録画の再開**:
  - recpt1 が途中で終わった場合（受信不良など）は、終了時刻まで同じファイルに追記で録り直します。
  - サーバーが停止・再起動した場合は、まだ終わっていない番組の続きを別のファイルに録ります。
- **空き容量**: 録画先の空きが `[record] min_free_gb` 未満なら録画を始めません。録画中に `stop_free_gb` 未満になったら録画を止めます。
- **競合**: 同じ時間帯の予約がチューナーの数を超えると、番組表と予約一覧で警告します。予約は受け付けますが、チューナーが空かない分は録画が始まりません。

## 注意

- **認証はありません**: `[server] listen = ":8080"` では、LAN 内の誰でも予約・取り消し・ダウンロードができます。このPCだけで使うなら `127.0.0.1:8080` にしてください。
- **録画ファイルは自動では削除しません**: 不要なファイルは `recordings/` から削除してください。

## 開発

```sh
bin/videoserver serve   # API (:8080)
make dev                # Vite の開発サーバー (http://localhost:5173、/api は :8080 に転送)
```

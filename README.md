# kinko

`kinko` は、開発用の秘密を age で暗号化して保管し、必要なときに名前を指定して
1 件ずつ取り出す小さな CLI です。

AI CLI や検索コマンドが設定ファイル全体を読んだときに、関係のない秘密までまとめて
画面やログへ流れる事故を減らすために作っています。ディスク上には暗号化した保管庫と、
参照名だけを書いたテンプレートを置きます。

> [!WARNING]
> 現在は prerelease です。マスターパスワード方式のコマンドと復旧の備え（`kinko backup`）は
> Windows / macOS / Linux の CI で test していますが、端末解除（Windows Hello・macOS Keychain・
> Linux Secret Service）は実機で確かめていません。版付きの配布成果物はまだ公開しておらず、
> 複数端末の同期は対象外です。

## なぜ作ったか

平文の設定ファイルを AI コーディングツールや検索コマンドが読むと、目的とは関係のない
秘密まで一緒に画面へ出ることがあります。

- 検索パターンが広すぎて、目的の行の隣にあった API key まで出た
- 改行コードの違いで設定ファイル全体が diff になった
- 一部だけ表示するつもりが、伏せ字処理を通さず全体を出した

どれも「ファイル全体を読める」ことが事故の前提です。そこで、実値入りの設定ファイルを
置かず、名前を指定して必要な 1 件だけを取り出す形にしました。操作を取り違えた場合の
露出範囲を小さくするための CLI です。

## できること

- 保管庫全体を age のパスフレーズ暗号化で保護する
- 秘密を `サービス名/用途` のような名前で追加、取得、削除する
- 値を表示せず、名前だけを一覧する
- `${kinko:名前}` を含む env テンプレートを展開し、子プロセスだけへ渡す
- 別の暗号化済み保管庫へエクスポートする
- 変更前後の保管庫を自動で世代として残し、USB メモリや別の PC へ追記だけで写す（`kinko backup`）
- Windows Hello / Credential Manager、macOS Keychain、Linux Secret Serviceへ接続する共通解除境界

暗号方式は自作せず、Go の [`filippo.io/age`](https://pkg.go.dev/filippo.io/age) を
利用しています。

## インストール

### GitHub Releases から

[Releases](https://github.com/ishizakahiroshi/kinko/releases) から、OS と CPU に合うファイルを
取ります（Windows は `.zip`、macOS と Linux は `.tar.gz`）。同じ場所の `SHA256SUMS` で
ファイルが壊れていないことを確かめてから展開し、中の `kinko`（Windows は `kinko.exe`）を
PATH の通った場所へ置きます。`kinko --version` で版を確認できます。

```powershell
# Windows の例（PowerShell）。<版> は取ったファイル名の版に置き換える
(Get-FileHash .\kinko_<版>_windows_amd64.zip -Algorithm SHA256).Hash.ToLower()
# 表示された値が SHA256SUMS の同じファイル名の行と一致することを確認する
```

```sh
# macOS / Linux の例。表示された値を SHA256SUMS の同じファイル名の行と比べる
shasum -a 256 kinko_<版>_linux_amd64.tar.gz
```

Releases の成果物は C コンパイラを使わずに作っています。そのため macOS 版は Keychain の
端末解除を含まず、マスターパスワードだけで使います。

### Go で入れる

Go 1.26 は source の最低言語版です。日常利用には security patch を含む現在サポートされる安定版を推奨し、CI は Go 1.27.2 で検査します（2026-10-11 確認）。

```sh
go install github.com/ishizakahiroshi/kinko@latest
```

ソースから試す場合は、リポジトリのルートで `go run . <command>` を使えます。

## 使い方

```sh
# 保管庫を作る。パスワードは画面に表示されません
kinko init

# 秘密を追加する。値を省くと安全な対話入力になります
kinko add example-service/api-token

# 名前だけを確認する
kinko list

# 1 件だけ標準出力へ取り出す
kinko get example-service/api-token

# 削除する
kinko rm example-service/api-token

# 別の暗号化保管庫へバックアップする
kinko export backup.age

# 端末解除の状態を確認する／明示的に登録・無効化する
kinko unlock status
kinko unlock setup --dry-run
```

`add` の値をコマンドライン引数で渡すこともできますが、プロセス一覧やシェル履歴に
残るため非推奨です。

`init` の余分な引数、`list` の2個以上の引数、空の名前、不正な option は入力前に拒否します。
名前に改行・端末制御文字・不可視文字は使えません。`add` の複数の値引数は従来どおり space で結合します。
`-` で始まる名前には `kinko get -- -example` のように `--` を指定してください。non-TTY の値省略 `add` は
「値1行、password 1行」の順です。`get` は末尾改行を付けず、stdout の書込み失敗は非0終了です。
`kinko help add` や `kinko add --help` でコマンドごとの使い方を確認できます。

新しい一時保管庫で一連の操作を試す手順と、実値を含まないテンプレートを
[合成データの例](examples/README.md) に用意しています。

## 子プロセスへ秘密を渡す

実値を含まないテンプレートを作ります。このテンプレートはリポジトリで管理できます。
ただし使うのは、自分か信頼できる人が書いたテンプレートに限ってください。テンプレートは、子へ渡す秘密の名前と、
任意の環境変数（`LD_PRELOAD`・`NODE_OPTIONS` など、子が読み込むコードを変えられるものを含む）を決められます。

```dotenv
API_TOKEN=${kinko:example-service/api-token}
APP_MODE=development
```

テンプレートを展開し、その環境を持つ子プロセスを起動します。

```sh
kinko run --env-file .env.tmpl -- your-command --flag
```

子の実行中に Ctrl+C を押したり `kinko` へ SIGTERM が送られたりしても、`kinko` が子より先に終わることは
ありません。macOS / Linux では `kinko` がそのまま子のコマンドに置き換わる（プロセス ID は同じ）ので、
signal は子へ 1 回だけ届き、終了コードも子のものになります。Windows では `kinko` が子の終了を待ち、
同じ終了コードで終わります。

実値を埋めた `.env` ファイルは作りません。`KINKO_PASSWORD` を自動処理で使った場合も、
そのマスターパスワードは子プロセスの環境から除外します。テンプレート側で
`KINKO_PASSWORD` を設定することも拒否します。

ただし、渡した個別の秘密は子プロセスから見えます。子プロセスが環境変数を表示、保存、
外部送信すれば漏洩します。`kinko run` は信頼できないプログラムを安全にする仕組みでは
ありません。他人が書いたテンプレート（clone したリポジトリや pull request で入った変更）は、実行前に
参照する名前と設定する変数を確かめてください。

## コマンド

| コマンド | 内容 |
|---|---|
| `kinko init` | 空の暗号化保管庫を作る |
| `kinko add <名前> [値]` | 秘密を追加または更新する。値の省略を推奨 |
| `kinko get <名前>` | 秘密を改行なしで標準出力へ出す |
| `kinko list [接頭辞]` | 値を出さず、名前を並べる |
| `kinko rm <名前>` | 秘密を削除する |
| `kinko run --env-file <テンプレート> -- <コマンド>` | テンプレートを展開して子プロセスを起動する |
| `kinko export <出力先>` | 別の暗号化保管庫へ全件を書き出す |
| `kinko unlock setup [--dry-run] [--yes] [--replace]` | この端末の OS credential へ登録する |
| `kinko unlock status` | provider、security level、binding、状態だけを表示する |
| `kinko unlock disable [--dry-run] [--yes]` | この端末の credential だけを削除する |
| `kinko backup status` | 手元の世代と PC 外の保存先の状態（未転送の件数など）を表示する |
| `kinko backup list` | 手元の世代を新しい順に表示する |
| `kinko backup add <場所>` / `remove <場所> [--yes]` | PC 外の保存先を登録する / 外す（写しは消さない） |
| `kinko backup push` | 未転送の世代を保存先へ写す（`add`・`rm` の後は自動で 1 回試す） |
| `kinko backup verify <場所>` | 保存先の写しを読み戻し、今のパスワードで開けるか確かめる |
| `kinko backup restore <世代> <復元先>` | 世代を新しいファイルへ復元する（上書きしない） |
| `kinko version` | バージョンを表示する |
| `kinko help [コマンド]` | 全体またはコマンドの使い方を表示する |

厳密な引数、別名、出力契約は [CLI reference](docs/reference_cli.md) を参照してください。

### 端末解除

`add`、`get`、`list`、`rm`、`run`、`export`、`backup` の source vault は、TTYで実行した場合に対応する
OS providerを1回だけ試します。providerが取得した master password でvaultを開き、暗号化JSONの
`vault_id`を照合します。照合に失敗した古いcredentialは、別のpasswordへ黙ってfallbackせず停止します。

空でない `KINKO_PASSWORD`、non-TTY、`kinko --master-password <command> ...` では OS UIを出しません。
未設定・未対応・UI表示前の利用不能だけは master passwordへ安全にfallbackし、OS認証のcancel、
retry exhaustion、timeout、DeviceBusy、request開始後のasync failure、stale credentialはその invocationを
停止します。provider呼び出しには既定10秒のdeadlineを適用し、`unlock status`と`unlock setup --dry-run`
は`availability`（Windows Helloの未設定・deviceなし・policy・busyを含む）も表示します。保存せずに
状態だけを確認します。Windowsは実ビルド22000未満では未対応としてHello interopとCredential Managerを呼びません。
Windowsは登録のときに、値を持たない目印をもう1件保存します。解除のときは本人確認の前にこの目印だけを見て、
無ければHelloを出さずにmaster passwordへ進みます。master passwordの入ったcredentialは本人確認の後にだけ読みます。
目印より前の版で登録した場合は、`kinko unlock setup`をもう一度実行すると目印が足されます。
実保存はTTYと明示確認が必要で、既存credentialの更新には`--replace`を指定します。

format 1の任意metadataとして`vault_id`を使う方式は2026-08-13に承認済みです。旧writerが未知fieldを
落とすと端末解除はstale credentialとして停止しますが、master passwordによる復旧は残ります。別々に
作成したvaultには異なるIDを付け、export backupだけは同じ論理vaultとしてsourceのIDを引き継ぎます。

## 設計の要点

- 暗号化は [age](https://github.com/FiloSottile/age) に委ね、独自暗号を実装しない
- 値だけでなく名前も暗号化し、利用サービス名を vault file に残さない
- 保存は暗号化済み一時 file を sync/close 後に置き換え、公開前の失敗で既存 vault を直接壊さない
- writer lock と読込時の暗号文 fingerprint を比較し、競合は開き直しを求めて拒否する
- 復号は age の認証された終端まで読み、余分な JSON と不正な format version を拒否する
- env template に missing reference があれば、空値で子プロセスを起動せず失敗する
- 保管庫全体を開ける `KINKO_PASSWORD` は、`run` の子プロセスへ継承しない

詳しいデータフロー、vault format、脅威モデルは
[Architecture reference](docs/reference_architecture.md) を参照してください。

## 保管庫とパスワード

保管庫の既定位置は、OS のユーザー設定ディレクトリ配下の `kinko/vault.age` です。
`KINKO_VAULT` で別の場所を指定できます。

パスワードの解除優先順位は、空でない `KINKO_PASSWORD`、TTYでの OS provider、端末からの
非表示入力です。non-TTYでは OS UIを起動せず、既存の標準入力契約へ戻ります。
`KINKO_PASSWORD` は自動処理に使えますが、環境変数は同じユーザーの別プロセスやログから見える
場合があります。手作業では設定しないでください。OS providerを明示的に使わない場合は
`kinko --master-password <command> ...` を使います。

パスワードを忘れた場合の復旧手段はありません。`kinko export` で別パスワードの
バックアップを作り、保管庫本体とは別の安全な場所へ置いてください。

### 消した・壊した・PC を失ったときの備え

`init`・`add`・`rm` のたびに、変更前と変更後の保管庫（暗号化されたまま）が自動で
`kinko-generations`（OS のユーザー設定ディレクトリ配下。`KINKO_GENERATIONS_DIR` で変更可）へ残ります。
最新 32 件と 30 日以内の世代を残し、それより古いものは自動で整理します。

```sh
kinko backup list                          # 手元の世代を新しい順に表示
kinko backup restore <hash> restored.age   # その時点の保管庫を新しいファイルへ戻す（上書きしない）
```

戻したファイルへ `KINKO_VAULT` を向けて `get` すれば、消した値を取り出して今の保管庫へ `add` できます。

今の保管庫そのものが開けなくなった（「保管庫の中身を解釈できません」など）ときは、`backup restore` も
使えません。`kinko-generations` の中のフォルダから、更新日時の新しい `.age` を 1 つずつ別の場所へコピーして
`KINKO_VAULT` を向け、同じパスワードで開けるものを探し、開けたら `kinko export` で新しいファイルへ書き出します。

手元の世代は同じ PC の中にあるので、PC の故障や紛失には備えられません。USB メモリや別の PC の共有フォルダなど、
PC の外の場所を登録すると、以後 `add`・`rm` のたびにそこへ自動で写します（最大 2 秒待ち、間に合わなければ
次の機会に写します）。写すのは追記だけで、保存先のファイルを消したり上書きしたりしません。
保存先は hard link に対応した filesystem（NTFS・ext4・APFS など）が必要です。市販の USB メモリに多い
FAT32 / exFAT は登録の時点で断るので、使う前に NTFS などで初期化してください。

```sh
kinko backup add E:\              # 保存先を登録して、今ある世代を写す
kinko backup status               # 未転送の件数、同じディスクかどうか、最後に確かめた時刻
kinko backup verify E:\           # 保存先の写しを読み戻して、今のパスワードで開けるか確かめる
```

保管庫と同じディスクの場所は「PC 外」に数えず、`status` でそう表示します。ただし同じ物理ディスクの別の
区画（パーティション）や、PC と同じ鞄に入れた USB メモリまでは見分けられないので、置き場所は自分で確かめてください。

PC を失ったときは、新しい PC で保存先の `kinko-backup` の中の最も新しい `.age` ファイルを別の場所へコピーし、
そこへ `KINKO_VAULT` を向けて同じパスワードで開きます。パスワードは保管庫の中には入れられないので、
紙に書いて、PC や USB メモリとは別の施錠できる場所に置いておくと、パスワードを忘れても戻せます
（その紙を見た人は保管庫を開けるので、置き場所に注意してください）。

### 保存先 filesystem と競合

同じ vault の同時書込みは、片方を明示的に拒否します。競合したコマンドは最新の vault を
開き直して再実行してください。lock は正規化した対象パスに `.lock` を付けた空ディレクトリで、
正常終了・通常エラー時に解除します。異常終了で残った lock は自動削除しません。
すべての writer の終了と対象を確認してから、その空の lock だけを手動で取り除いてください。

既存の export 先は上書きせず、完成した暗号文だけを新規公開します。旧 format 1 の source に
ID が無い場合は source を一度保存して ID を付け、backup に同じ ID を引き継ぎます。
その後の export が失敗しても、source への ID 付与は残り得ます。
新規作成と export は `os.Link` による hard link を使うため、対応するローカル filesystem が必要です。
FAT / exFAT など hard link 非対応 FS では新規作成・export・`backup add` の保存先は非対応で、安全に失敗します。
手元の NTFS では合成 Create / Export を確認しましたが、未検証 FS を対応済みとは扱いません。
network/sync filesystem、hard-link 別名、第三者による directory/lock 変更への排他保証はありません。
暗号文 file の sync は行いますが directory metadata の fsync はなく、完全な電源断耐性は保証しません。
公開後に lock 解除が失敗した場合は保存済みの可能性があるため、再実行前に開き直して確認します。
[保存手順と制約](docs/reference_architecture.md#保存手順) も確認してください。

## 安全性の境界

`kinko` が減らすのは、主に「平文の設定ファイル全体を不用意に読んだため、複数の秘密が
まとめて漏れる」リスクです。次の問題までは解決しません。

- `kinko get` の出力を履歴、ログ、ファイルへ保存する操作
- 子プロセスや、その子孫プロセスによる環境変数の表示や外部送信
- 端末、ユーザーアカウント、実行中プロセス自体の侵害
- マルウェア、管理者権限、メモリダンプ、OS の swap に対する完全な防御
- チーム共有、権限分離、監査ログ、自動ローテーション、クラウド同期
- パスワードを忘れたときの復旧（世代や PC 外の写しも同じパスワードで暗号化されています）
- `rm` で消した値の完全な消去（世代や PC 外の写しには残ります。漏れた値は発行元で失効させてください）
- 同じ OS 権限で動く別プロセスへの、秘密の名前・実値の隠蔽

## AI エージェントごとに保管庫を分ける

複数の AI エージェントやジョブへ渡す秘密を分けたいときは、`KINKO_VAULT` と
別のマスターパスワードを使って、エージェントごとに小さな保管庫を用意できます。
追加の機能は不要です。`list` が返すのはその保管庫の名前だけで、`run` の
テンプレートが自分の保管庫に無い名前を参照すれば、子プロセスを起動せず失敗します。
そのため「そのエージェントが知ってよい名前と値だけを入れた保管庫」そのものが、
そのエージェントへ渡せる秘密の上限になります。

この分離が境界として機能するには、エージェントごとに別の OS ユーザーで
動かすことが前提です。同じ OS ユーザーで動く別プロセスは、OS のプロセス情報
（例: Linux の `/proc/<pid>/environ`）から `KINKO_VAULT` や `KINKO_PASSWORD` を
読み取れるため、同じユーザー内では名前も値も分離できません。エージェントごとの
OS ユーザー作成とパスワードの配布は `kinko` ではなく運用側の設定です。
合成データだけの確認手順は
[examples/per-agent-vaults.md](examples/per-agent-vaults.md) を参照してください。

## 開発

```powershell
go test -count=1 ./...
go vet ./...
```

秘密や実環境の識別子が公開ファイルへ入っていないかは、GitHub Actions の
`secrets-scan`（doxguard 0.2.0 strict）と `gitleaks` が push と pull request ごとに検査します。
doxguard を導入した Linux x64 環境では、次で同じ検査を手元でも実行できます。

```sh
DOXGUARD_PACKAGE_ROOT=<doxguard を入れた場所>/node_modules/doxguard \
  node scripts/secrets-scan.dual.mjs --native-only --all-tracked
```

## 背景

設計を始める前に、1Password、age、SOPS、Windows/macOS/Linux の標準秘密保管を
一次資料から比較しました。その過程と「既存製品で足りると分かったうえで、なぜ小さく
自作するのか」は、次の記事に残しています。

- [secret manager を自作するために、1Password と age と SOPS と OS 標準の秘密保管を白書ベースで読み解いた](https://qiita.com/ishizakahiroshi/items/b999eff900b43a7a8b52)

記事は背景と当初構想、リポジトリのコードと reference は現在の仕様です。両者が異なる
場合は、現在のコードを優先します。

1Password、SOPS + age、OS 標準の秘密保管で要件を満たせるなら、それらを選ぶ方が
適切です。`kinko` は既存製品を置き換える万能な secret manager ではなく、ローカルの
小さな用途と「一度に取り出す秘密を絞る」設計に焦点を当てています。

## ライセンス

[MIT License](LICENSE)

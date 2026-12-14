---
type: reference
status: stable
tags: [architecture, security, age]
last_reviewed: 2026-10-11
---

# kinko architecture reference

この文書は、`kinko` の現在の設計、安全性の境界、暗号化保管庫の扱いを説明する。
現行仕様の正本は Go ソースとテストであり、この文書と差がある場合はコードを優先する。

## 背景と現在地

設計の出発点は、平文の設定ファイルを検索したとき、目的とは関係のない秘密まで同じ
画面や AI CLI の会話ログへ流れたことだった。注意力やプロンプトだけに頼らず、ファイル
全体を読んでも実値へ到達できない配置へ変えることを狙っている。

背景調査と当初構想は、次の記事にまとめている。

- [secret manager を自作するために、1Password と age と SOPS と OS 標準の秘密保管を白書ベースで読み解いた](https://qiita.com/ishizakahiroshi/items/b999eff900b43a7a8b52)

記事は 2026 年 7 月時点の構想を含む。現在の実装との差は次のとおり。

| 項目 | 現在の状態 |
|---|---|
| Go と `filippo.io/age` を使う | 実装済み |
| `init`, `add`, `get`, `list`, `run`, `export` | 実装済み |
| 秘密の削除 | `rm` として実装済み |
| マスターパスワード | 実装済み |
| 変更前後の世代保存・PC 外への追記転送・復元（`kinko backup`） | 実装済み（Issue #5 の方式）。network 共有の保存先、別 PC での復元、macOS / Linux 実機は未確認 |
| Windows Hello + Credential Manager 連携 | build 22000以上のadapter実装済み。Windows 11実機acceptance未完了 |
| macOS Keychain user presence | `darwin && cgo` adapter実装済み。macOS実機acceptance未完了。Releases の成果物（CGO なし）には含まれない |
| Linux Secret Service 連携 | `session-protected` adapter実装済み。対象desktop acceptance未完了 |
| GitHub Releases の配布成果物 | tag 駆動の `release.yml` を用意済み。branch での試し実行のみで、版付きの公開はまだ無い |

未提供項目と実機acceptance待ちは、提供時期を約束するロードマップではない。

## 設計原則

### 1. 一度に公開する秘密を最小化する

`get` は名前を指定して 1 件だけ返す。`list` は名前だけを返し、値を混ぜない。
取り違えや不用意な画面出力が起きても、保管庫全件が同時に露出しにくい形にする。
`list` の「1行に1件」の見え方を保つため、新しく保存する名前に改行・端末制御文字・
不可視文字は受け付けない。

### 2. ディスクへ平文の env ファイルを作らない

`run` は参照名だけのテンプレートをメモリ上で展開し、子プロセスの環境へ渡す。
実値を埋めた一時 `.env` は作らない。

### 3. 暗号は自作しない

パスフレーズ暗号化と復号は `filippo.io/age` の scrypt recipient / identity に委ねる。
`kinko` が実装するのは、JSON の格納形式、CLI、名前単位の操作、ファイル置換である。

age の仕様と実装は以下を参照する。

- https://age-encryption.org/
- https://github.com/FiloSottile/age

### 4. 既存の保管庫を直接書きつぶさない

保存時は同じディレクトリに一時ファイルを書き、flush と close を終えてから対象パスへ
rename する。暗号文の書き込み途中で失敗したとき、既存ファイルを半端な内容へ変えない
ための設計である。

変更前後の暗号文は[手元の世代](#手元の世代)へ保存する。全 filesystem にわたるクラッシュ耐性は
保証していない。writer lock と暗号文 snapshot 比較で協調 writer の
競合を拒否する。network/sync filesystem や非協調 writer まで排他できるものではない。

### 5. 強い資格情報を子プロセスへ渡さない

`KINKO_PASSWORD` は保管庫全体を開ける。`run` が渡す個別 secret より強いため、親環境に
存在しても子環境から除外する。Windows の環境変数名は大文字小文字を区別しないため、
除外とテンプレートの予約名判定は全 OS で case-insensitive に行う。
親環境にテンプレートと同じ名前（Windows では大文字小文字だけ違う名前を含む）があるときは、
テンプレートの値が子へ渡る（テンプレートの行を親環境の後ろに足し、`os/exec` が最後の値に寄せる）。

## データフロー

```text
vault.age                 .env.tmpl
(age 暗号文)              (参照名のみ)
    |                         |
    | 復号                    | 読み込み
    +-----------+-------------+
                |
          kinko run のメモリ
          ${kinko:name} を展開
                |
                | 個別値だけを環境変数へ追加
                | KINKO_PASSWORD は除外
                v
             子プロセス
```

子プロセスが起動した後は、そのプロセスと子孫が渡された個別値を読める。プロセス終了時に
OS が環境を破棄するが、`kinko` は Go runtime 内の文字列を明示的にゼロ化しない。

## 端末解除のデータフロー

通常のTTY commandは `internal/unlock` の同じserviceを使う。空でない `KINKO_PASSWORD` は
OS UIより先に使い、non-TTYまたは `--master-password` ではproviderを呼ばない。TTYでは
providerを1 invocationにつき最大1回呼ぶ。

```text
TTY command
    |
    +-- KINKO_PASSWORDあり ----------------------> age vault open
    |
    +-- OS provider unlock ----------------------> password + vault_id
              |                                      |
              | provider failure before UI           +-- vault.Open + ID照合
              |                                      |       |
              +-- master password fallback           |       +-- success: same session
                                                     |       +-- mismatch/open error: stop
                                                     v
                                              add/get/list/rm/run/export
```

OS credentialにはvault pathそのものではなく、正規化絶対pathをhashしたroute keyを使う。
credential payloadの`vault_id`と暗号化JSON内のIDを照合するため、同じpathへ別vaultを置いた
場合の取り違えを黙ってpassword promptへ流さない。WindowsはRtlGetVersionでbuild 22000以上かを先に
確認し、旧buildではHello interopとCredential Managerを呼ばない。Credential Managerには
route ごとに 2 件を保存する。master passwordとvault_idを入れたcredential（`kinko/unlock/v1/<route key>`）と、
値を持たない登録の目印（`kinko/unlock-registered/v1/<route key>`）である。Credential Managerは読むと値ごと
返すため、本人確認の前に見るのは目印だけにする。目印が無ければHelloを出さずに`not-configured`として
master passwordへfallbackし、目印があればCheckAvailabilityAsyncで利用可能性と
active application HWNDを確認し、UserConsentVerifierの成功後に
master passwordの入ったcredentialを読む`application-gated`、macOSはKeychain access controlに任せる
`credential-bound`、Linux Secret Serviceはlogin keyringの状態を保証しないため
`session-protected`と表示する。

## 保管庫の形式

暗号化前の論理形式は、version と名前から値への map を持つ JSON である。

```json
{
  "version": 1,
  "vault_id": "16 bytes as lowercase hex, optional for legacy format 1",
  "secrets": {
    "example-service/api-token": "<secret value>"
  }
}
```

この JSON 全体を age で暗号化する。値だけでなく名前も暗号文の中に入るため、保管庫
ファイルを読んだだけでは、利用サービスや用途の名前も分からない。

現在の format version は `1`。version は整数の `1` だけを受理し、未指定・0・負数・null は拒否する。
future version は更新を促す。`secrets` は object が必須で、未指定・null は拒否する。
age 復号後の JSON object は1個だけとし、二度目の Decode が認証済み EOF に到達することを要求する。
これにより複数 age chunk にまたがる末尾空白の先の切断・改変も拒否する。JSON 末尾の別 object / garbage、
重複 top-level field / secret名、string以外の個別値（nullを含む）も拒否する。未知の任意 metadata は次回保存・export でも保持する。
JSON / stream error の詳細に平文が混ざらないよう、診断は固定文面にする。2026-08-13に承認した方式では`vault_id`を旧format 1に無い場合も読める任意metadataとして扱い、
新規作成または次回の成功した保存で付与する。旧binaryが未知fieldを落として保存するとIDが消えるため、
端末解除はstale credentialとして停止するが、master passwordによる復旧は残る。別々に作成したvaultには
異なるIDを付け、同じpasswordでも取り違えを検出する。export backupはsourceのIDを引き継ぎ、同じ論理vault
として扱う。必須構造を変える場合はversionを上げ、既存形式の読み込み互換を維持するformat 2 child planへ分離する。

## 保存手順

`Create` / `Open` は絶対パス化し、対象および親 directory の symlink を解決する。
対象は通常 file に限り、dangling symlink は拒否する。`Open` は暗号文の SHA-256 fingerprint を
memory に保持する。これは更新検出用で、暗号認証の代替ではない。

`Vault.Save` は次の順序で処理する。

1. `<正規化対象>.lock` を排他的 mkdir で作る。存在すれば待たずに `ErrLocked`
2. lock 内で現在の暗号文 fingerprint と読込時 snapshot を比較。不一致・削除は `ErrConflict`
3. 任意の vault ID が無ければ付与する
4. 手元の世代（export を除く）: 現在の暗号文を「変更前の世代」として保存し、確定の印を付ける。
   暗号化 JSON の任意 field `generation` へ、新しい世代 ID・親世代（変更前の暗号文の SHA-256）・時刻を書く
5. JSON 全体を age の暗号文へ変換し、「変更後の世代」を確定の印なしで保存する
6. 同じ directory に暗号化 temp を作り、Unix 系では mode `0600` にする
7. 暗号文を write、file sync、close
8. 更新は temp を対象へ rename。新規作成 / export は hard link で完成済み temp を公開し、
   既存の名前があれば原子的に拒否する。Stat→Rename だけで新規を作らない
9. 成功後に snapshot を更新し、変更後の世代へ確定の印を付ける。自分の temp を best-effort 削除し、lock を解除

公開前の保存・置換失敗では元の暗号文を保持する。世代を保存できない場合も、原本を置き換えずに失敗する。
競合した snapshot は自動再試行しない。

### 手元の世代

置き場は `KINKO_GENERATIONS_DIR`、未設定なら `<os.UserConfigDir()>/kinko-generations`（既定の保管庫の
directory の外）。その下に vault ID から作った不透明な名前の collection directory を作り、vault ID 自体は
暗号文の外へ書かない。世代は暗号文そのものを `<暗号文の SHA-256>.age` として、同じ名前があれば内容を
比べて再利用し、別の内容なら `ErrGenerationConflict` で止める（上書きしない）。新規公開は temp の
sync・close の後に hard link で行い、読み戻して hash を照合する。確定の印は `<hash>.ok` の空 file。
印の無い世代は、原本の置き換え前に止まった変更（中断候補）である。原本の置き換え後に印を付ける前で
止まった場合は、次の保存が現在の暗号文を変更前の世代として保存するときに印を付けて直す。

世代は通常の保管庫と同じ形式なので、同じ password で開ける。親世代の情報は暗号化された中身にだけあり、
旧 kinko で保存すると `generation` は前の値のまま残る（親子関係はその保存の分だけずれる）。Unix 系では
世代の directory も sync するが、Windows では directory の sync を行わない。

保持（DESIGN の暫定既定）: 確定済みの世代のうち「更新時刻の新しい 32 件」「30 日以内」「今の原本」「保護の印
`<hash>.pin` があるもの」のどれかに当たるものを残し、それ以外を保存の成功後に消す。印の無い中断候補は消さない。
整理の失敗は保存の失敗にせず、次の保存で再試行する。collection の合計が 512 MiB を超えそうなら先に整理し、
それでも超える場合は原本を置き換えずに `ErrGenerationsFull` で止める（読み出しは続けられる）。80% を超えたら
CLI が stderr に 1 行の注意を出す。

### PC 外の保存先

保存先の一覧（場所・目印 ID・登録時のディスク識別・同じディスクか）は暗号化された文書の任意 field
`backup_destinations` に持ち、平文の設定 file を作らない。export はこの field と `generation` を写さない。
保存先には `kinko-backup/<collection>/` を作り、乱数の目印 `.kinko-destination` を置く。転送の前後に、root が
あること・目印が一致すること・ディスク識別が登録時と同じことを確かめ、違えば何も写さない。保存先の root が
消えても kinko は作り直さない（抜いた USB の mount point が空の local folder に変わる事故を、目印の不一致で止める）。
写すのは確定済みの世代だけで、新規の名前として追記し、削除・整理・上書きは伝えない。写しは hard link で公開する
ので、保存先も hard link に対応した filesystem である必要がある。登録（`backup add`）のときに collection の中で
hard link を試し、作れなければ目印を書く前に登録を拒む（FAT / exFAT の USB メモリは保存先に使えない）。
保存先に正しい写しが無い世代は手元の保持の整理から外す。整理で消す候補になった世代に限り、保存先の同じ名前の
file が通常 file で、大きさが手元と同じで、中身の hash が名前と一致するかを読み戻して確かめ、合わなければ
（壊れた写し・置かれた別の file・リンク）写していないものとして手元に残す。`pending` の数え方は名前の有無のままで、
壊れた写しは `verify` で見つける。ディスク識別は volume / filesystem の単位で、同じ物理ディスクの別 partition や、物理的に
同じ場所に置いた媒体までは見分けられない（PC 外かどうかの最終確認は利用者に残る）。
保存先は共有フォルダのように他人が書き込める場合があるため、kinko が作る `kinko-backup` と `<collection>` が
symlink / junction になっていたら、登録・転送・確認のどれでも使わない（root 自体は利用者が選んだ mount point や
link でもよい）。`verify` の記録 `.kinko-verified` は、既存のパスを開かずに一時 file から rename で置き換え、
その名前に通常 file 以外があれば記録を拒否する。リンク先の別 file を切り詰める書き込みはしない。
`status` で読むときも、通常 file であること・128 byte 以内であること・hash 先頭（小文字 hex 12 文字）と
RFC 3339 の時刻の形であることを確かめ、合わなければ中身を表示せず `invalid` とする（端末の制御文字を流さない）。
記録は保存先に平文で置くため、保存先へ書ける人による確認時刻の偽装までは防がない。
保存先の file（目印・確認記録・写し）を読むときは、どれも同じ読み方をする。Lstat で通常 file かと大きさを確かめ、
1 回だけ開き（Unix では最後の名前のリンクを辿らず、FIFO で書き手を待たない）、開いた handle でも通常 file で
同じ file かを確かめ、上限（目印は 64 byte、確認記録は 128 byte、写しは手元の大きさか世代の容量）までしか読まない。
合わない目印は登録したものと違う保存先として扱う。これで、保存先へ書ける人が目印を FIFO や大きな file に
置き換えても、`status` や保存のたびの整理が止まったり、メモリを使い切ったりしない。`verify` と `restore` は、
hash を確かめた bytes をそのまま復号し、同じ path を開き直さない。

`add` / `rm` の後の自動転送は別 goroutine で行い、2 秒で待つのをやめる。待つのをやめた後に process が終わると、
保存先に `.gen-*.tmp` が残ることがある（暗号文だけが入る）。`verify` は写しの hash を全件照合し、1 件を同じ password で
開いて件数を返す。restore は世代を byte 単位でそのまま新しい file に書くので、復元した file は元の vault ID・保存先の
登録を持つ。復元した file を本体として使い続ける場合は、旧い保管庫を使わないこと（同じ vault ID の世代が同じ
collection に並ぶ）。
`export` は空の destination を先に作らず、公開失敗後に destination を削除しない。
旧 format 1 の source に ID が無い場合は source を先に保存し、同じ ID を copy する。
backup の公開が失敗しても、この互換 metadata の付与は残り得る。

lock は異常終了後も残る。時間や PID で奪うと生存 writer を誤判定できるため、自動回収しない。
すべての writer が終了したことと正規化対象を利用者が確認してから、空の lock だけを取り除く。
通常エラーでは defer で解放し、lock 解放の失敗も報告する。公開後の lock 解放失敗では保存自体は
完了している可能性があるため、状態を開き直して確認する。異常終了や OS cleanup エラーで残った
`.kinko-*.tmp` には暗号文だけが入る。

排他の前提は同じ実装を使う協調 writer と、mkdir / hard link / rename を提供するローカル FS。
既存 symlink alias は同じ lock へ解決するが、hard-link 別名、network/sync FS、第三者による
親 directory・symlink・lock の差替え、旧 writer / 非協調 writer は保証外。
新規作成は hard link 非対応 FS では失敗し、危険な上書き方式へ fallback しない。
1個の `Vault` の同時 goroutine 利用は非対応で、各操作で別の `Open` を使う。
provider の path-based credential route は既存互換のため変えていない。

Windows では mode bit より ACL が優先される。既定保存先はユーザー設定ディレクトリだが、
`KINKO_VAULT` で共有ディレクトリを指定した場合の ACL までは `kinko` が構成しない。

## backupからの復元と新端末

`kinko export` はGoogle Drive等の同期・retention・cloud account認証を行わず、別のage暗号化
fileを作るだけである。新端末では同期済みbackupへ`KINKO_VAULT`を向け、master passwordで
`get`または`unlock setup --dry-run`を実行してから、その端末のproviderをsetupする。古い端末の
OS credentialが無くてもmaster passwordがあれば復旧できる。sourceに`vault_id`がある場合は
export先へ引き継ぐため、同じ論理vaultとして扱える。

password違いまたはage暗号文の破損は、ageの制約上 `ErrWrongPassword` として同じ扱いになる。
future formatは更新を要求し、provider credentialのpasswordで開けない場合とvault ID不一致はstale
credentialとして停止する。provider credentialを得た後でも、保管庫が無い・読めない・新しい形式などの
理由は、その理由のまま表示して停止する（password promptへは進まない）。これらを越える自動復旧、Google Drive API、cloud同期の監視はkinkoの責務ではない。

変更前後の暗号文は、原本のフォルダの外（OS の利用者データ領域）へ自動で世代保存する（上の「手元の世代」。
同じ disk なので PC 全損の備えには数えない）。利用者が `kinko backup add` で指定した保存先（別媒体・別 PC）へは
追記だけで転送し、転送先へ削除や整理を伝えない（上の「PC 外の保存先」）。復元は原本を上書きせず別の場所へ行う。
外部サービスの account や token は kinko に持たせず、cloud sync・network service は引き続き持たない。

## 脅威モデル

### 減らせるリスク

- リポジトリや設定ディレクトリを `cat`, `grep`, diff したときの実値露出
- 1 回の不用意な取得で、保管庫の全値をまとめて表示する事故
- 保管庫ファイルだけを持ち出された場合の平文露出
- 値だけでなく、秘密の名前から利用サービスを推測されること
- 保存途中の失敗で既存保管庫を途中まで上書きすること
- `KINKO_PASSWORD` を `run` の子プロセスへそのまま継承すること
- 対応OSのcredentialを毎回通常password promptへ露出させること（実機acceptance済みの環境に限る）
- `add` / `rm` の誤操作や保管庫 file の削除・破損で、直前の内容を失うこと（手元の世代の保持範囲内）
- PC の故障・紛失で保管庫を失うこと（PC 外の保存先へ写し終えた世代まで。同じパスワードが必要）

### 保護しないもの

- 正しいパスワードを知る利用者、同じ権限で動く悪意あるコード
- 侵害された OS、管理者権限、キーロガー、デバッガ、メモリダンプ
- `get` の標準出力をログ、履歴、ファイル、AI の会話へ流す操作
- 子プロセスが個別 secret を表示、保存、外部送信すること
- 入手元を信頼できないテンプレート（保管庫の任意の名前を参照し、`LD_PRELOAD`・`NODE_OPTIONS` など子が読み込む
  コードを変える環境変数を設定できる。kinko は参照名と変数名を制限しない）
- 子孫プロセスへの環境変数継承
- swap、hibernation、crash dump に平文が残る可能性
- 弱いマスターパスワードに対するオフライン推測
- パスワード忘れからの復旧（パスワードの控えは利用者が別に保管する）
- 保持範囲を過ぎた世代、PC 外へ写す前の世代、全ての写しを同時に失った場合
- 世代や PC 外の写しに残る、消したはずの古い値（漏れた値は発行元で失効させる）
- lock を守らない writer、hard-link 別名、network/sync FS による同時変更
- 同じ OS 権限で動く別プロセスへの、秘密の名前・実値の隠蔽。同一権限のプロセスは
  `KINKO_VAULT`・`KINKO_PASSWORD` を読み得るため、エージェント間の分離は
  `KINKO_VAULT` と別パスワードに加えて別 OS ユーザーを前提とする。
  解除を許した保管庫の中では、名前の一覧も個々の値も取得できる。

### AI が発見できる機能と、使える資格情報

[Issue #17](https://github.com/ishizakahiroshi/kinko/issues/17) の設計比較。発行元で用途・対象・期限を絞り、AI ごとに失効できる資格情報を用意する。その上で、使わせる AI にどこまで見せてよいかを決める。

| 案と構成 | AI に見えるもの・誤表示の範囲 | 導入・復旧の負担 |
| --- | --- | --- |
| A　AI → 専用 vault → 子コマンド | `list` はその vault の全名、`get` は指定した実値 1 件を出す。`run` は子にテンプレートの参照分の実値を渡す。子がログに書けば会話にも入り得る。 | 既存 CLI で開始できる。各 vault の暗号化コピーとパスワードを別々に保管する。 |
| B　AI → 機能一覧 ／ 管理者 → 非公開対応表 | 想定する AI に公開できる機能名（例 `read_item`）、引数と結果の型だけを載せる。実サービスの識別子、秘密名との対応、解除手段は別の OS 権限で管理する。AI が vault を解除できる配置では A と同じ範囲が見える。 | 管理者が一覧・対応表の版をそろえて復元する。実行を許す場合は、実行側で認可する経路も必要。 |
| C　AI → 許可した操作 → 別 OS ユーザーの実行側 → 発行元 | AI は結果だけを受け取る。実行側は呼出元・操作・対象・引数・頻度を検査し、任意コマンドを受け付けない。結果やログに値を含める事故、許可操作の繰り返しは残る。 | 維持負担が最も大きい。実行側の vault・認可設定・対応表を一緒に復旧し、操作ごとに再検査する。 |

初期案は A。名前自体を伏せる必要が生じたときに B、実値を AI に渡せない操作に C を別件で検討する。B の「公開」は対象 AI に読ませてよいという意味で、外部公開は必要ない。TLS で値を配っても受け取った側には平文が残る。追加 CLI やネットワークサービスの採用はこの比較では決めない。

名前だけが漏れたときは、推測される用途・対象と、実値や実行権限まで渡ったかを確かめる。実値が漏れたときは該当 AI の利用を止め、発行元で失効・履歴確認・限定資格情報の再発行を行う。古い暗号化世代に残る値も失効対象に含め、新しい値で動作とバックアップを確認する。

## 運用上の不変条件

- 保管庫、実値入り `.env`、パスワードを Git へ入れない
- `add` の値は原則として引数ではなく非表示入力で渡す
- `KINKO_PASSWORD` は非対話処理に限定し、手作業の常設環境変数にしない
- `run` で起動するコマンドと、読み込むテンプレートの両方を信頼境界として扱う（テンプレートは保管庫の任意の名前を
  参照でき、`NODE_OPTIONS` などの任意の環境変数を設定できる）
- `export` のバックアップを本体とは別の安全な場所へ置く
- PC の故障に備えるなら、保管庫と別のディスクの保存先を `kinko backup add` で登録し、`backup verify` で開けることを確かめる
- 世代ファイルを直接 `add` / `rm` しない（`backup restore` で新しい file に戻してから使う）
- `export` はsource vaultの`vault_id`を引き継ぎ、backupから復元したときのprovider照合を保つ
- パスワード変更は、別パスワードへの `export` と切替で行う
- 競合エラーを無視せず最新の vault を開き直し、旧 writer と混在させない

## 非目標

現在の `kinko` は、1Password、SOPS、Vault、OS keychain の代替を完成させるものではない。
次の機能は現在のスコープ外である。

- チームのユーザー管理と secret ごとの ACL
- ネットワークサービス、クラウド同期、Web UI
- 監査ログ、利用承認、secret の自動ローテーション
- Git で暗号文の構造差分をレビューする部分暗号化
- vaultのdata keyを分離するformat 2、hardware-backed key、Secure Enclave、TPM
- OS adapterの実機acceptanceが済んでいない環境での端末解除保証

必要な機能がこの範囲に入る場合は、既存の secret manager を選ぶ方が適切である。

## 検証対応表

| 保証したいこと | 主な検証 |
|---|---|
| 暗号化後に同じ値を復元できる | `Test保管庫は書いた内容をそのまま読み戻せる` |
| 誤パスワードを拒否する | `Test違うパスワードでは開けない` |
| 名前と値が暗号文へ平文で残らない | `Test保管庫のファイルに平文が残らない` |
| 既存保管庫を `Create` で上書きしない | `Test既存の保管庫を上書きしない`, `TestConcurrentInitProcessesPublishExactlyOnce` |
| stale snapshot を拒否する | `TestStaleSnapshotCannotLoseAnotherUpdate`, `TestStaleProcessCannotOverwriteAnotherProcess` |
| symlink alias / crash lock | `TestSymlinkAliasesShareLockAndSnapshot`, `TestCrashedWriterLockIsNeverStolen` |
| 置換失敗・temp cleanup | `TestReplacementFailurePreservesOriginalAndReleasesLock` |
| age EOF / JSON / version を厳格に読む | `TestOpenRejectsInvalidJSONVersionAndUnauthenticatedEOF` |
| 未知の任意 metadata を保持 | `TestUnknownMetadataSurvivesSaveAndExport` |
| 保存前の失敗で既存内容を壊さない | `Test保存に失敗しても既存の保管庫を壊さない` |
| format 1 legacy / vault ID互換 | `Test既存format1はVaultIDなしでも開けて次回保存で付与される` |
| provider credentialとvaultの取り違えを止める | `TestOpenVaultProviderMismatchStopsWithoutPasswordFallback` |
| providerの期限切れでsetup/status/disableを無期限待ちしない | `TestProviderLifecycleDeadlineStopsBlockingFake` |
| request開始後の認証失敗で二重promptしない | `TestOpenVaultProviderPromptFailuresStopWithoutPasswordFallback`, Windows consent result tests |
| Windowsのunsafe HWNDを採用しない | `TestSelectActiveApplicationWindowRejectsUnsafeCandidates`, `TestNoActiveApplicationWindowDoesNotInvokeConsentRequest` |
| source / backupのvault ID継承 | `TestExportPreservesVaultID` |
| 子へマスターパスワードを渡さない | `TestChildEnvironmentDoesNotInheritVaultPassword` |
| 親環境の同じ名前よりテンプレートの値が子へ届く | `TestTemplateValueWinsOverParentEnvironment` |
| テンプレートで予約変数を再注入させない | `TestExpandRejectsReservedPasswordVariable` |
| 停止の signal で `run` が子より先に終わらない | `TestRunWaitsForChildAfterStopSignal` |
| Unix の `run` は子に置き換わり、process group への signal が子へ 1 回だけ届き、子の signal による終了がそのまま見える | `TestRunReplacesKinkoWithChild`, `TestRunGroupStopSignalReachesChildOnce`, `TestRunChildSignalDeathIsSeenAsSignal` |
| 子に置き換わってもテンプレートの値が親環境の同じ名前より優先される | `TestLastValueEnvironmentKeepsTemplateValue` |
| テンプレートの 1 行の上限 | `TestExpandLineLengthLimit` |
| 変更前後の世代と lineage | `TestGenerationsKeepEveryStepAndLinkLineage`, `TestLegacyVaultBaselineIsStored` |
| 世代を保存できなければ原本を変えない・中断候補と印の修復 | `TestGenerationStoreFailureLeavesVaultUnchanged`, `TestInterruptedSavesAreReconciled` |
| 保持の整理と容量の上限 | `TestRetentionKeepsNewestCountWhenOld`, `TestRetentionKeepsEverythingWithinAge`, `TestRetentionNeverRemovesCandidatesOrPinned`, `TestCapacityStopsWritesButKeepsReads` |
| PC 外への追記だけの転送・抜いた保存先の取り違え | `TestPushCopiesCommittedGenerationsAppendOnly`, `TestOfflineDestinationIsNotRecreatedAndProtectsGenerations` |
| 保存先の確認・非上書きの復元 | `TestVerifyDestinationOpensTheLiveCopyAndDetectsDamage`, `TestRestoreWritesANewFileAndLeavesTheVault` |
| 保存先に置かれたリンクを辿らない | `TestVerifyDoesNotWriteThroughAPlantedLink`, `TestLinkedBackupFolderIsNotUsed` |
| hard link 非対応の保存先を登録しない・壊れた写しの世代を整理しない | `TestAddDestinationRejectsFilesystemWithoutHardLinks`, `TestPruneKeepsGenerationWhoseDestinationCopyIsDamaged` |
| 保存先の file は通常 file として上限まで読み、リンク・FIFO・大きな目印で止まらない | `TestDestinationMarkerIsReadOnlyAsASmallPlainFile`, `TestVerifyDestinationTreatsALinkedCopyAsDamaged`, `TestRestoreRefusesALinkedGeneration`, `TestDestinationReadsDoNotWaitOnASwappedInFIFO`, `TestDestinationStatesDoNotWaitOnAFIFOMarker`（後ろ 2 つは Linux / macOS） |
| 書き込みと転送の同時実行・時計の巻き戻り | `TestPushWhileWritingKeepsDestinationConsistent`, `TestClockRollbackDoesNotLoseGenerations` |
| 製品の scrypt の強さ（test だけ下げる） | `TestProductionSaveKeepsDefaultScryptWorkFactor` |
| backup command の一連操作と出力に値が出ない | `TestBackupCommandsEndToEnd`, `TestBackupOutputHasNoSecretValues` |

`TestDailyWorkflowInSubprocesses` は Go test executable から production command 関数を呼び、合成データの
`init -> add -> get -> list -> run -> export -> backup reopen -> rm`、子の input/output/exit と
case-insensitive password 非継承を検査する。`TestGetClosedStdoutFailsInSubprocess` は get 出力失敗、
`TestInvalidArgumentsDoNotConsumeInputOrCreateVault` は入力前の拒否を検査する。
この helper は main の dispatch/exit 写像を模倣するので、実 CLI executable の end-to-end 検収とは区別する。
各 SHA で何が実行できたか、skip と実機未確認は案件 report に記録し、test の存在だけで成功としない。
release 前には対象 OS の実 CLI と native user-presence を別々に再確認する必要がある。

FAT / exFAT など hard link 非対応 FS での新規作成・export・`backup add` の保存先は非対応であり、安全に失敗する。
未検証の FS を対応済みとは扱わない。

## CI toolchain と native source 検査

2026-10-11 の初回 Go CI は Go 1.25.0 の標準ライブラリ警告
[GO-2026-4971](https://pkg.go.dev/vuln/GO-2026-4971) を検出したため、CI の Go を当時の修正版へ上げた。
2026-12-14 時点では [GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038) の修正を含む
[公式 stable Go 1.27.5](https://go.dev/dl/?mode=json) を CI と release workflow で使う。`go.mod` の最低 version と
module dependencies は変更しない。3 OS test/vet、Ubuntu race、govulncheck は弱化しない。

Darwin の一時 C memory は `memset_s` を使って消去してから release/free する。
[Apple libc の仕様](https://github.com/apple-oss-distributions/Libc/blob/main/string/NetBSD/memset_s.3) に従い、
最適化除去されない zeroing を保持する。source contract test は CRLF/LF だけを正規化し、消去順序は同じく必須。
source contract / compile の成功と実機 Keychain user-presence は別の証拠として扱う。

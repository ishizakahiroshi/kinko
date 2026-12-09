# Changelog

この形式は [Keep a Changelog](https://keepachangelog.com/ja/1.1.0/) に従い、版は
[Semantic Versioning](https://semver.org/lang/ja/) で付けます。

## [Unreleased]

最初の版（0.1.0）に向けた内容です。公開時にこの節を `## [0.1.0] - <日付>` へ改めます。

### Added

- 保管庫の作成と、名前を指定した秘密の追加・取得・一覧・削除（`init` / `add` / `get` / `list` / `rm`）
- `${kinko:名前}` を含む env テンプレートを展開して子プロセスだけへ渡す `run`
- 別の暗号化済み保管庫へ書き出す `export`
- 端末解除（`unlock setup` / `unlock status` / `unlock disable`）と、OS の解除を使わない
  `--master-password`。Windows は Windows Hello と Credential Manager、Linux は desktop の
  Secret Service を使う。macOS の Keychain は C コンパイラ付きで作った場合だけ含まれる
- 保存時の競合検出（開いた後に他の書き込みがあれば上書きせず止める）と書き込み lock
- GitHub Releases への配布（Windows / macOS / Linux、amd64 と arm64）と `SHA256SUMS`
- 復旧の備え: `init` / `add` / `rm` のたびに変更前後の保管庫を自動で世代として残す（最新 32 件と 30 日以内、
  上限 512 MiB）。`kinko backup status / list / add / remove / push / verify / restore`。登録した PC 外の保存先へは
  変更のたびに追記だけで写し（最大 2 秒待ち）、削除・上書きはしない。復元は新しいファイルへ書き、今の保管庫は変えない
- 環境変数 `KINKO_GENERATIONS_DIR`（手元の世代の置き場）
- `kinko help <コマンド>` と `<コマンド> --help` によるコマンド別の使い方表示

### Changed

- source から作るには Go 1.26 以上が必要（age v1.3.2・D-Bus v5.2.4・x/term v0.48.0 などへ更新）
- Windows の端末解除は、登録のときに値を持たない目印をもう 1 件保存し、解除のときは本人確認の前に目印だけを見る。
  目印より前の版で登録した場合は、`kinko unlock setup` をもう一度実行すると目印が足される（それまでは master password の入力へ進む）
- `run` の停止の扱い: Unix では `kinko` が子の command に置き換わり、signal は子へ 1 回だけ直接届く。Windows では
  Ctrl+C などを受けても子の終了を待つ
- help の成功出力は標準出力へ出し、引数エラーでは全体 help を毎回出さず `kinko help` への案内を付ける

### Fixed

- 正しい UTF-8 でない名前・値を保存する前に断る
- PC 外の保存先: hard link を作れない filesystem は登録のときに断る。古い世代を消す前に写しを hash で照合する。
  保存先のファイルは通常ファイルだけを上限付きで読み、検証の記録は形を確かめてから表示する
- 端末解除: 未登録なら本人確認の前に master password へ進み、保管庫を開けないときの原因をそのまま伝える
- Linux の `unlock setup --replace` で、既存の credential が別の collection にあれば止める
- 保管庫のフォルダがまだ無いときも `kinko init` の案内を出す
- 既存の保管庫がある `kinko init` は password を聞く前に分かりやすく拒否する
- 秘密の名前に改行・端末制御文字・不可視文字を保存前に拒否する

### Documentation

- env テンプレートを、子へ渡すコマンドと同じ信頼境界として明記
- AI エージェントごとに保管庫とパスワードを分ける運用と、別 OS ユーザーが要る境界（`examples/per-agent-vaults.md`）
- 合成データの手順で、世代（`KINKO_GENERATIONS_DIR`）も一時フォルダへ向ける
### 確認の状態

- マスターパスワード方式は Windows / macOS / Linux の CI で test 済み
- 端末解除の実機確認: Windows は確認待ち、macOS と Linux は未検証

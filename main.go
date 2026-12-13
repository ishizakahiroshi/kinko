// kinko は秘密を暗号化して保管し、必要なときだけ 1 件ずつ取り出す道具。
//
// # なぜ作るのか
//
// 開発機で AI CLI を並行して動かしていると、平文の設定ファイルに置いた秘密が
// うっかり画面へ出る事故が起きる。grep が余計な行を拾う、diff が全行を出す、
// といった形で、どれも「ファイル全体を読める」ことが前提になっている。
//
// ファイル全体を読む経路そのものを無くせば、その形の事故は起こせなくなる。
// kinko は名前を指定して 1 件だけ取り出す。取り違えても手に入るのは 1 件。
//
// # 使い方
//
//	kinko init                                    保管庫を作る
//	kinko add <名前>                              秘密を入れる（値は入力を求める）
//	kinko get <名前>                              秘密を 1 件出す
//	kinko list [接頭辞]                           名前の一覧（値は出さない）
//	kinko rm <名前>                               秘密を消す
//	kinko run --env-file <テンプレ> -- <コマンド>  参照を実値へ展開して起動する
//	kinko export <出力先>                         別ファイルへ書き出す（バックアップ）
//	kinko unlock status                           端末解除の状態を表示する
//
// # 暗号は自作していない
//
// 暗号化は filippo.io/age に丸投げしている。この道具が持つのは CLI の使い勝手と
// ファイルの置き換え方だけで、鍵導出も暗号方式も age の判断に従う。
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ishizakahiroshi/kinko/internal/cli"
	"github.com/ishizakahiroshi/kinko/internal/vault"
)

// version はビルド時に埋め込む。
//
//	go build -ldflags "-X main.version=v0.1.0"
var version = "dev"

func main() {
	if err := run(); err != nil {
		var childErr *cli.ChildExitError
		if errors.As(err, &childErr) {
			// 子プロセスは既に自分のstdout/stderrへ出力し終えている。
			// ここで追加のメッセージを出すと、子と同じ終了コードで
			// 終わるという契約に余計な行が混ざる。
			os.Exit(childErr.Code)
		}

		// 使い方の誤りと、保管庫の状態による失敗を、同じ形で出す。
		// 利用者にとってはどちらも「次に何をすればいいか」が知りたいだけなので、
		// 種類ごとに書式を変えない。
		fmt.Fprintln(os.Stderr, err)

		if errors.Is(err, vault.ErrWrongPassword) {
			fmt.Fprintln(os.Stderr, "パスワードを確かめてください。忘れた場合、中身を取り出す手段はありません。")
		}
		os.Exit(1)
	}
}

func run() error {
	args := os.Args[1:]
	options := cli.CommandOptions{}
	if len(args) > 0 && args[0] == "--master-password" {
		options.MasterPasswordOnly = true
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New("コマンドを指定してください（一覧は kinko help）")
	}

	command, args := args[0], args[1:]
	if len(args) == 1 && isHelpFlag(args[0]) {
		if text, ok := commandHelp(command); ok {
			fmt.Fprint(os.Stdout, text)
			return nil
		}
	}

	switch command {
	case "init":
		return cli.Init(args)
	case "add", "set":
		return cli.AddWithOptions(args, options)
	case "get":
		return cli.GetWithOptions(args, options)
	case "list", "ls":
		return cli.ListWithOptions(args, options)
	case "rm", "remove", "delete":
		return cli.RemoveWithOptions(args, options)
	case "run":
		options.ReplaceProcess = true
		return cli.RunWithOptions(args, options)
	case "export":
		return cli.ExportWithOptions(args, options)
	case "unlock":
		return cli.UnlockWithOptions(args, options)
	case "backup":
		return cli.BackupWithOptions(args, options)
	case "version", "--version", "-v":
		if len(args) != 0 {
			return errors.New("使い方: kinko version")
		}
		fmt.Println(version)
		return nil
	case "help", "--help", "-h":
		if len(args) == 0 {
			usage(os.Stdout)
			return nil
		}
		if len(args) != 1 {
			return errors.New("使い方: kinko help [コマンド]")
		}
		text, ok := commandHelp(args[0])
		if !ok {
			return fmt.Errorf("不明なコマンド: %s（一覧は kinko help）", args[0])
		}
		fmt.Fprint(os.Stdout, text)
		return nil
	default:
		return fmt.Errorf("不明なコマンド: %s（一覧は kinko help）", command)
	}
}

func isHelpFlag(arg string) bool { return arg == "--help" || arg == "-h" }

func canonicalCommand(command string) string {
	switch command {
	case "set":
		return "add"
	case "ls":
		return "list"
	case "remove", "delete":
		return "rm"
	case "--version", "-v":
		return "version"
	case "--help", "-h":
		return "help"
	default:
		return command
	}
}

func commandHelp(command string) (string, bool) {
	switch canonicalCommand(command) {
	case "init":
		return `使い方: kinko init

新しい空の保管庫を作ります。既存の保管庫は上書きしません。
パスワードは2回入力します。8文字以上必要です。
`, true
	case "add":
		return `使い方: kinko add <名前> [値]

秘密を追加または更新します。値を省くと画面に表示しない入力になります。
引数で値を渡すと、プロセス一覧やシェル履歴に残るため非推奨です。
名前に制御文字や不可視文字は使えません。
`, true
	case "get":
		return `使い方: kinko get <名前>

秘密を1件だけ標準出力へ出します。末尾改行は付きません。
値以外を標準出力へ混ぜません。
`, true
	case "list":
		return `使い方: kinko list [接頭辞]

値は出さず、秘密の名前だけを辞書順で出します。
接頭辞を付けると case-sensitive で絞り込みます。
`, true
	case "rm":
		return `使い方: kinko rm <名前>

秘密を削除します。変更前の暗号化世代は残ります。
復元は kinko backup list と kinko backup restore を使います。
`, true
	case "run":
		return `使い方: kinko run --env-file <テンプレート> -- <コマンド> [引数...]

${kinko:名前} を実値へ展開し、子プロセスの環境変数として渡します。
実値を書いた一時ファイルは作りません。KINKO_PASSWORD は子へ渡しません。
`, true
	case "export":
		return `使い方: kinko export <出力先>

全件を新しい暗号化保管庫へ書き出します。出力先が既にある場合は上書きしません。
書き出し先のパスワードを空にすると、元と同じパスワードを使います。
`, true
	case "unlock":
		return `使い方: kinko unlock <setup|status|disable> [オプション]

  kinko unlock setup [--dry-run] [--yes] [--replace]   端末解除を登録する
  kinko unlock status                                  状態だけを表示する
  kinko unlock disable [--dry-run] [--yes]             端末解除を無効にする
`, true
	case "backup":
		return `使い方: kinko backup <status|list|add|remove|push|verify|restore> ...

  kinko backup status                     世代と保存先の状態を表示する
  kinko backup list                       手元の世代を新しい順に表示する
  kinko backup add <場所>                 PC 外の保存先を登録して写す
  kinko backup remove <場所> [--yes]      保存先の登録を外す（写しは消さない）
  kinko backup push                       未転送の世代を保存先へ写す
  kinko backup verify <場所>              保存先の写しを開けるか確かめる
  kinko backup restore <世代> <復元先>    世代を新しいファイルへ復元する
`, true
	case "version":
		return `使い方: kinko version

バージョンを表示します。
`, true
	case "help":
		return `使い方: kinko help [コマンド]

全体または指定したコマンドの使い方を表示します。
`, true
	default:
		return "", false
	}
}

func usage(out io.Writer) {
	fmt.Fprint(out, `kinko — 秘密を暗号化して保管し、1 件ずつ取り出す

使い方:
  kinko init                                     保管庫を作る
  kinko add <名前> [値]                          秘密を入れる（値を省くと入力を求める）
  kinko get <名前>                               秘密を 1 件出す
  kinko list [接頭辞]                            名前の一覧（値は出さない）
  kinko rm <名前>                                秘密を消す
  kinko run --env-file <テンプレ> -- <コマンド>   参照を実値へ展開して起動する
  kinko export <出力先>                          別ファイルへ書き出す（バックアップ）
  kinko unlock setup [オプション]                端末解除を登録する
  kinko unlock status                            端末解除の状態を表示する
  kinko unlock disable [オプション]              端末解除を無効にする
  kinko backup status                            世代と PC 外の保存先の状態を表示する
  kinko backup list                              手元の世代を新しい順に表示する
  kinko backup add <場所>                        PC 外の保存先を登録して写す
  kinko backup remove <場所> [--yes]             保存先の登録を外す（写しは消さない）
  kinko backup push                              未転送の世代を保存先へ写す
  kinko backup verify <場所>                     保存先の写しを開けるか確かめる
  kinko backup restore <世代> <復元先>           世代を新しいファイルへ復元する
  kinko version                                  バージョンを表示する
  kinko help [コマンド]                          全体またはコマンドの使い方を表示する

オプション:
  kinko --master-password <command> ...          OS providerを使わずpasswordを入力する

環境変数:
  KINKO_VAULT            保管庫の場所（既定はユーザー設定ディレクトリ配下）
  KINKO_PASSWORD         パスワード（自動処理用。手で使うときは設定しないこと）
  KINKO_GENERATIONS_DIR  手元の世代の置き場（既定はユーザー設定ディレクトリ配下の kinko-generations）

テンプレの書き方（このファイルはリポジトリへ入れてよい）:
  DB_PASSWORD=${kinko:myapp/db_password}
  SMTP_USER=noreply@example.com
  使うのは自分か信頼できる人が書いたテンプレートに限る。テンプレートは、子へ渡す
  秘密の名前と、任意の環境変数（LD_PRELOAD・NODE_OPTIONS など）を決められる。
`)
}

package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

const testPassword = "correct-horse-battery-staple"

// 記事で挙げた故障モードのうち「暗号化はできたが復号できない」を潰すテスト。
// 初回の使用で発覚する類だが、発覚したときには中身が入っているので、
// 作った直後に機械で確かめておく。
func Test保管庫は書いた内容をそのまま読み戻せる(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	want := map[string]string{
		"app/db_password": "p@ss word with spaces",
		"app/token":       "0123456789abcdef",
		// 日本語・改行・記号が壊れないこと。JSON と age を通すので、
		// バイト列がそのまま戻る必要がある。
		"note/japanese":  "日本語のメモ\n2行目\tタブ",
		"note/symbols":   `{"quoted": "value"} \ ' " $ ${kinko:x}`,
		"note/empty":     "",
		"very/long/name": strings.Repeat("a", 10000),
	}
	for k, val := range want {
		if err := v.Set(k, val); err != nil {
			t.Fatalf("Set(%s): %v", k, err)
		}
	}
	if err := v.Save(testPassword); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reopened, err := Open(path, testPassword)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if reopened.Count() != len(want) {
		t.Errorf("件数 = %d, want %d", reopened.Count(), len(want))
	}
	for k, expected := range want {
		got, err := reopened.Get(k)
		if err != nil {
			t.Errorf("Get(%s): %v", k, err)
			continue
		}
		if got != expected {
			t.Errorf("Get(%s) の値が変わっている（長さ %d → %d）", k, len(expected), len(got))
		}
	}
}

// 不正な UTF-8 を受け入れると、保存時の JSON で U+FFFD へ黙って置き換わり、
// 名前が衝突すると重複 key の保管庫が書かれて以後開けなくなる。
// Set の時点で拒否し、保存した保管庫が開けるままであることを確かめる。
func TestSetは不正なUTF8の名前と値を拒否し保管庫は開けるまま(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")
	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, value string }{
		{"example-service/\xe9", "synthetic-value"},
		{"example-service/\xff", "synthetic-value"},
		{"example-service/token", "synthetic\xffvalue"},
	}
	for _, c := range cases {
		if err := v.Set(c.name, c.value); !errors.Is(err, ErrInvalidUTF8) {
			t.Errorf("Set(名前 %d byte, 値 %d byte) err = %v, want ErrInvalidUTF8", len(c.name), len(c.value), err)
		}
	}
	if v.Count() != 0 {
		t.Fatalf("拒否したはずの項目が残っている: %d 件", v.Count())
	}
	if err := v.Set("example-service/token", "synthetic-value"); err != nil {
		t.Fatal(err)
	}
	if err := v.Save(testPassword); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, testPassword)
	if err != nil {
		t.Fatalf("保存後に開けない: %v", err)
	}
	if reopened.Count() != 1 {
		t.Fatalf("件数 = %d, want 1", reopened.Count())
	}
}

func TestSetは制御文字や不可視文字を含む名前を拒否する(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")
	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"example-service/one\ntwo",
		"example-service/\x1btwo",
		"example-service/\u200btwo",
		"example-service/\u2028two",
	} {
		if err := v.Set(name, "synthetic-value"); !errors.Is(err, ErrInvalidName) {
			t.Errorf("Set(%q) err = %v, want ErrInvalidName", name, err)
		}
	}
	if v.Count() != 0 {
		t.Fatalf("拒否したはずの項目が残っている: %d 件", v.Count())
	}
	for _, name := range []string{"example-service/日本語", "example service/token with spaces"} {
		if err := v.Set(name, "synthetic-value"); err != nil {
			t.Errorf("Set(%q) を拒否した: %v", name, err)
		}
	}
}

func Test親ディレクトリが無い保管庫はinitの案内を出す(t *testing.T) {
	for name, path := range map[string]string{
		"file":   filepath.Join(t.TempDir(), "vault.age"),
		"parent": filepath.Join(t.TempDir(), "not-created-yet", "vault.age"),
	} {
		_, err := Open(path, testPassword)
		if err == nil || !strings.Contains(err.Error(), "kinko init") {
			t.Fatalf("%s: Open(missing) = %v, want the kinko init guidance", name, err)
		}
		if _, statErr := os.Stat(filepath.Dir(path)); name == "parent" && !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Open created the missing parent directory: %v", statErr)
		}
	}
}

func Test違うパスワードでは開けない(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := v.Set("a", "b"); err != nil {
		t.Fatal(err)
	}
	if err := v.Save(testPassword); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(path, "wrong-password-entirely"); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("err = %v, want ErrWrongPassword", err)
	}
}

func Test保管庫のファイルに平文が残らない(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	// 値だけでなく名前も暗号化される必要がある。名前だけでも
	// 「どのサービスの秘密を持っているか」が分かってしまう。
	if err := v.Set("service-name-should-be-hidden", "secret-value-should-be-hidden"); err != nil {
		t.Fatal(err)
	}
	if err := v.Save(testPassword); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"secret-value-should-be-hidden", "service-name-should-be-hidden"} {
		if strings.Contains(string(raw), needle) {
			t.Errorf("保管庫のファイルに %q がそのまま含まれている", needle)
		}
	}
	if !strings.HasPrefix(string(raw), "age-encryption.org/") {
		t.Error("age の形式になっていない")
	}
}

func Test既存の保管庫を上書きしない(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	if _, err := Create(path, testPassword); err != nil {
		t.Fatal(err)
	}
	// 2 回目の Create が通ると、中身の入った保管庫が一度の操作で消える。
	if _, err := Create(path, testPassword); err == nil {
		t.Error("既存の保管庫を上書きできてしまった")
	}
}

func TestSetした名前の前後空白はGetとDeleteでも同じ扱い(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	// Setは前後の空白をtrimして保存する。Get/Deleteが同じtrimをしないと、
	// 追加した名前そのままの綴りでは取り出せない・消せないという非対称が起きる。
	if err := v.Set(" token ", "value"); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(" token "); err != nil || got != "value" {
		t.Fatalf("Get(前後空白あり) = %q, err=%v, want value", got, err)
	}
	if err := v.Delete(" token "); err != nil {
		t.Fatalf("Delete(前後空白あり): %v", err)
	}
	if _, err := v.Get("token"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete後もGetできてしまった: err=%v", err)
	}
}

func Test無い名前はErrNotFound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if err := v.Delete("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete の err = %v, want ErrNotFound", err)
	}
}

func Test一覧は名前だけを返す(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"z/last", "a/first", "m/middle"} {
		if err := v.Set(k, "value-"+k); err != nil {
			t.Fatal(err)
		}
	}

	names := v.Names()
	// 並びが安定していないと、一覧の差分を取るたびに順番が変わる。
	want := []string{"a/first", "m/middle", "z/last"}
	if len(names) != len(want) {
		t.Fatalf("件数 = %d, want %d", len(names), len(want))
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("names[%d] = %s, want %s", i, names[i], want[i])
		}
	}
	// 値が混ざっていないこと。
	for _, n := range names {
		if strings.HasPrefix(n, "value-") {
			t.Errorf("一覧に値が混ざっている: %s", n)
		}
	}
}

func Test保存に失敗しても既存の保管庫を壊さない(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Set("keep", "original-value"); err != nil {
		t.Fatal(err)
	}
	if err := v.Save(testPassword); err != nil {
		t.Fatal(err)
	}

	// 空のパスワードで保存を試みて失敗させる。
	if err := v.Save(""); err == nil {
		t.Fatal("空のパスワードで保存できてしまった")
	}

	// 失敗しても、前の内容がそのまま読めること。
	reopened, err := Open(path, testPassword)
	if err != nil {
		t.Fatalf("失敗後に開けない: %v", err)
	}
	got, err := reopened.Get("keep")
	if err != nil || got != "original-value" {
		t.Errorf("失敗後の値 = %q（err=%v）, want original-value", got, err)
	}
}

func Test新規保管庫にはVaultIDがあり保存後も変わらない(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")

	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	id := v.VaultID()
	if !validVaultID(id) {
		t.Fatalf("VaultID = %q, want 32桁のhex", id)
	}
	if err := v.Set("service", "value"); err != nil {
		t.Fatal(err)
	}
	if err := v.Save(testPassword); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.VaultID() != id {
		t.Fatalf("再読込後のVaultID = %q, want %q", reopened.VaultID(), id)
	}
}

func Test既存format1はVaultIDなしでも開けて次回保存で付与される(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-vault.age")
	writeLegacyVault(t, path, testPassword)

	legacy, err := Open(path, testPassword)
	if err != nil {
		t.Fatalf("legacy Open: %v", err)
	}
	if legacy.VaultID() != "" {
		t.Fatalf("legacy VaultID = %q, want empty", legacy.VaultID())
	}
	if got, err := legacy.Get("legacy"); err != nil || got != "value" {
		t.Fatalf("legacy secret = %q, err=%v", got, err)
	}

	if err := legacy.Save(testPassword); err != nil {
		t.Fatalf("legacy Save: %v", err)
	}
	reopened, err := Open(path, testPassword)
	if err != nil {
		t.Fatalf("reopen migrated vault: %v", err)
	}
	if !validVaultID(reopened.VaultID()) {
		t.Fatalf("migrated VaultID = %q, want 32桁のhex", reopened.VaultID())
	}
	if got, err := reopened.Get("legacy"); err != nil || got != "value" {
		t.Fatalf("migrated secret = %q, err=%v", got, err)
	}
}

func Test不正なVaultIDは開けない(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid-vault.age")
	writeEncryptedJSON(t, path, testPassword, map[string]any{
		"version":  1,
		"vault_id": "not-a-vault-id",
		"secrets":  map[string]string{},
	})

	if _, err := Open(path, testPassword); err == nil {
		t.Fatal("不正なVaultIDを含む保管庫が開けてしまった")
	}
}

func Test将来のformatは開けない(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future-vault.age")
	writeEncryptedJSON(t, path, testPassword, map[string]any{
		"version": FormatVersion + 1,
		"secrets": map[string]string{},
	})

	if _, err := Open(path, testPassword); err == nil || !strings.Contains(err.Error(), "新しい形式") {
		t.Fatalf("future format error = %v", err)
	}
}

func writeLegacyVault(t *testing.T, path, password string) {
	t.Helper()
	writeEncryptedJSON(t, path, password, map[string]any{
		"version": 1,
		"secrets": map[string]string{"legacy": "value"},
	})
}

func writeEncryptedJSON(t *testing.T, path, password string, value any) {
	t.Helper()
	var plain bytes.Buffer
	if err := json.NewEncoder(&plain).Encode(value); err != nil {
		t.Fatal(err)
	}
	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		t.Fatal(err)
	}
	var encrypted bytes.Buffer
	w, err := age.Encrypt(&encrypted, recipient)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encrypted.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Keep the public main branch's concurrent-create regression after integration.
func Test古い読み込みからの保存は競合として拒否される(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")
	if _, err := Create(path, testPassword); err != nil {
		t.Fatal(err)
	}
	a, err := Open(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Set("example-service/first", "synthetic-first"); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(testPassword); err != nil {
		t.Fatal(err)
	}
	if err := b.Set("example-service/second", "synthetic-second"); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(testPassword); !errors.Is(err, ErrConflict) {
		t.Fatal("stale save must preserve ErrConflict")
	}
	current, err := Open(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := current.Get("example-service/first"); err != nil {
		t.Fatal("the earlier update disappeared")
	}
}

func TestCreateは保存時にも既存を置き換えない(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.age")
	stale := &Vault{path: path, doc: document{Version: FormatVersion, Secrets: map[string]string{}}}
	if _, err := Create(path, testPassword); err != nil {
		t.Fatal(err)
	}
	before := readCiphertext(t, path)
	if err := stale.Save(testPassword); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("stale create must return ErrAlreadyExists, got %v", err)
	}
	if !bytes.Equal(before, readCiphertext(t, path)) {
		t.Fatal("stale create changed the existing ciphertext")
	}
}

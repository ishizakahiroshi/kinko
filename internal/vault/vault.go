// Package vault は秘密の保管庫を読み書きする。
//
// # 暗号は自分で書かない
//
// 暗号処理は filippo.io/age に丸投げする。このパッケージが持つのは
// 「JSON をどう詰めるか」「ファイルをどう安全に置き換えるか」だけで、
// 鍵導出も暗号方式も age の判断に従う。
//
// 暗号を自作すると、間違いが「動くけれど守れていない」という形で出る。
// テストは通り、日常の操作も成功し、破られたときにだけ分かる。
// そこは既に検証された実装へ預ける。
//
// # ファイルの形
//
// 平文の中身は次の JSON で、それを age で丸ごと暗号化したものが vault ファイルになる。
//
//	{
//	  "version": 1,
//	  "vault_id": "optional-32-hex-character-id",
//	  "secrets": { "example-service/admin": "…", "package-registry/token": "…" }
//	}
//
// `vault_id` is optional so an existing format 1 vault remains readable. It is
// added on the next successful save and is used only to bind an OS unlock
// credential to the encrypted vault contents.
//
// キー名も暗号化される。SOPS のような部分暗号化（キーは平文・値だけ暗号）に
// しないのは、こちらは git へコミットしないためである。差分を読む必要がないなら、
// キー名まで隠すほうが漏れる情報が少ない。
package vault

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"filippo.io/age"
)

// FormatVersion は vault ファイルの形式。
//
// 形を変えるときはここを上げ、読み込み側で古い形も読めるようにする。
// 「読めなくなった」は秘密の全損に直結するので、後方互換は必ず残す。
const FormatVersion = 1

// ErrNotFound は指定した名前の秘密が無いことを表す。
var ErrNotFound = errors.New("kinko: 指定された名前の秘密がありません")

// ErrWrongPassword はパスワードが違う（または壊れている）ことを表す。
var ErrWrongPassword = errors.New("kinko: パスワードが違うか、保管庫が壊れています")

// ErrInvalidUTF8 は名前か値が UTF-8 として正しくないことを表す。
//
// 保管庫の中身は JSON で、encoding/json は不正なバイトを U+FFFD へ黙って
// 置き換える。名前が置き換えで衝突すると重複 key の保管庫が書かれ、以後
// 開けなくなるので、保存より前に拒否する。値は表示しない。
var ErrInvalidUTF8 = errors.New("kinko: 名前と値は UTF-8 の文字列にしてください（任意のバイナリは base64 などで保存してください）")

// ErrInvalidName は名前が端末出力や一行一覧を壊す文字を含むことを表す。
var ErrInvalidName = errors.New("kinko: 名前に制御文字や不可視文字は使えません")

type document struct {
	Version int                        `json:"version"`
	VaultID string                     `json:"vault_id,omitempty"`
	Secrets map[string]string          `json:"secrets"`
	Extra   map[string]json.RawMessage `json:"-"`
}

// Vault は開いている保管庫。1つの値の同時 goroutine 利用はサポートしない。
// 別の Open / process 間の保存は lock と ciphertext snapshot で調停する。
type Vault struct {
	path     string
	doc      document
	snapshot [sha256.Size]byte
	loaded   bool
	// noGenerations is set only for export copies, which are not changes to a vault.
	noGenerations bool
	// notices are value-free notes from the last Save (see SaveNotices).
	notices []string
}

// Create は新しい保管庫を作る。
//
// 既にファイルがある場合は失敗する。上書きすると、既存の秘密が
// 一度の操作ミスで全部消えるため。
func Create(path, password string) (*Vault, error) {
	if password == "" {
		return nil, errors.New("kinko: パスワードが空です")
	}
	canonical, err := canonicalPath(path, true)
	if err != nil {
		return nil, err
	}

	v := &Vault{
		path: canonical,
		doc:  document{Version: FormatVersion, Secrets: map[string]string{}},
	}
	if _, err := v.EnsureID(); err != nil {
		return nil, err
	}
	if err := v.Save(password); err != nil {
		return nil, err
	}
	return v, nil
}

// Open は既存の保管庫を開く。
func Open(path, password string) (*Vault, error) {
	if password == "" {
		return nil, errors.New("kinko: パスワードが空です")
	}

	canonical, err := canonicalPath(path, false)
	if err != nil {
		// Before the first init the parent folder does not exist either.
		if errors.Is(err, os.ErrNotExist) {
			return nil, missingVaultError(path)
		}
		return nil, err
	}
	raw, err := os.ReadFile(canonical)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, missingVaultError(path)
		}
		return nil, fmt.Errorf("kinko: 保管庫を読めません: %w", err)
	}

	doc, err := decryptDocument(raw, password)
	if err != nil {
		return nil, err
	}
	return &Vault{path: canonical, doc: doc, snapshot: sha256.Sum256(raw), loaded: true}, nil
}

// decryptDocument decrypts and validates vault ciphertext that is already in
// memory. Open uses it for the vault file; backup verify and restore use it for
// bytes whose hash they have already checked, so the file is not read twice.
func decryptDocument(raw []byte, password string) (document, error) {
	identity, err := age.NewScryptIdentity(password)
	if err != nil {
		return document{}, fmt.Errorf("kinko: 鍵を組み立てられません: %w", err)
	}

	plain, err := age.Decrypt(bytes.NewReader(raw), identity)
	if err != nil {
		// age は「パスワード違い」と「ファイル破損」を区別しない。
		// 利用者にとって最初に確かめるのはパスワードなので、そちらを前に出す。
		return document{}, ErrWrongPassword
	}

	// A second Decode must reach authenticated EOF, including whitespace across
	// age chunks. A single Decode can return before the final authentication tag.
	decoder := json.NewDecoder(plain)
	var doc document
	if err := decoder.Decode(&doc); err != nil {
		return document{}, errors.New("kinko: 保管庫の中身を解釈できません")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return document{}, errors.New("kinko: 保管庫の終端を検証できません")
	}
	if doc.Version > FormatVersion {
		return document{}, fmt.Errorf(
			"kinko: この保管庫は新しい形式です（形式 %d・このコマンドは %d まで）。kinko を更新してください",
			doc.Version, FormatVersion)
	}
	if doc.Version != FormatVersion || doc.Secrets == nil {
		return document{}, errors.New("kinko: 保管庫の形式が不正です")
	}
	if doc.VaultID != "" && !validVaultID(doc.VaultID) {
		return document{}, errors.New("kinko: 保管庫の識別子が不正です")
	}
	return doc, nil
}

func missingVaultError(path string) error {
	return fmt.Errorf("kinko: 保管庫がありません（kinko init で作成してください）: %s", path)
}

// Get は秘密を1件取り出す。
func (v *Vault) Get(name string) (string, error) {
	name = strings.TrimSpace(name)
	value, ok := v.doc.Secrets[name]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return value, nil
}

// ValidateName は保存前の名前が、保存と一覧表示に使える形かを確かめる。
// 前後の空白は保存時に除去されるため、その除去後の名前を検査する。
func ValidateName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("kinko: 名前が空です")
	}
	if !utf8.ValidString(name) {
		return ErrInvalidUTF8
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ErrInvalidName
		}
	}
	return nil
}

// Set は秘密を追加・更新する。
func (v *Vault) Set(name, value string) error {
	name = strings.TrimSpace(name)
	if err := ValidateName(name); err != nil {
		return err
	}
	if !utf8.ValidString(value) {
		return ErrInvalidUTF8
	}
	v.doc.Secrets[name] = value
	return nil
}

// Delete は秘密を消す。
func (v *Vault) Delete(name string) error {
	name = strings.TrimSpace(name)
	if _, ok := v.doc.Secrets[name]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	delete(v.doc.Secrets, name)
	return nil
}

// Names は保管している名前の一覧を返す（値は返さない）。
//
// 一覧に値を混ぜないのは、`kinko list` が「何が入っているか確かめる」ための
// コマンドであり、値を見る用途は `kinko get` に分けているため。
// 一覧のたびに全部の値が画面へ出ると、その画面が新しい漏洩経路になる。
func (v *Vault) Names() []string {
	names := make([]string, 0, len(v.doc.Secrets))
	for name := range v.doc.Secrets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Count は保管している件数を返す。
func (v *Vault) Count() int { return len(v.doc.Secrets) }

// Path は保管庫の場所を返す。
func (v *Vault) Path() string { return v.path }

// VaultID は、同じ保管庫かどうかを照合するための内部識別子を返す。
//
// 識別子は暗号化されたJSONの内側にあり、CLIの出力へ出さない。旧format 1
// の保管庫では空文字を返す。新しい書き込み、または端末解除のsetup時に
// EnsureIDを呼び出して付与する。
func (v *Vault) VaultID() string { return v.doc.VaultID }

// EnsureID は識別子が無い保管庫へランダムな識別子を付与する。
func (v *Vault) EnsureID() (string, error) {
	if v.doc.VaultID != "" {
		return v.doc.VaultID, nil
	}

	raw := make([]byte, vaultIDBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("kinko: 保管庫の識別子を作れません: %w", err)
	}
	v.doc.VaultID = hex.EncodeToString(raw)
	return v.doc.VaultID, nil
}

// SetVaultID はexportなどで論理vaultの識別子を引き継ぐ。
func (v *Vault) SetVaultID(id string) error {
	if !validVaultID(id) {
		return errors.New("kinko: 保管庫の識別子が不正です")
	}
	v.doc.VaultID = id
	return nil
}

// Save は保管庫を書き出す。
//
// # 途中で失敗しても壊さない
//
// 同じファイルへ直接書くと、書き込みの途中で電源が落ちたときに
// 「半分だけ新しい」ファイルが残る。age の暗号ファイルは途中で切れると
// 全部読めなくなるので、それは秘密の全損になる。
// 一時ファイルへ書き切ってから置き換える。
func (v *Vault) Save(password string) error {
	return v.save(password, os.Rename)
}

// replace is injected only by package tests; production always uses os.Rename.
func (v *Vault) save(password string, replace func(string, string) error) (err error) {
	if password == "" {
		return errors.New("kinko: パスワードが空です")
	}
	unlock, err := lockWriter(v.path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	current, err := v.checkSnapshot()
	if err != nil {
		return err
	}
	if _, err := v.EnsureID(); err != nil {
		return err
	}
	dir := filepath.Dir(v.path)

	// Local generations: keep the ciphertext being replaced ("before") and the
	// new ciphertext ("after") outside the vault directory before the vault is
	// replaced, so a mistaken add/rm or a lost vault file can be recovered.
	// If either generation cannot be stored, the vault is left unchanged.
	var store *generationStore
	if !v.noGenerations {
		store, err = openGenerationStore(v.doc.VaultID)
		if err != nil {
			return err
		}
		parent := ""
		if current != nil {
			before, err := store.put(current)
			if err != nil {
				return err
			}
			// The live ciphertext is committed by definition. This also repairs a
			// missing marker when a previous save stopped after replacing the vault.
			if err := store.markCommitted(before); err != nil {
				return err
			}
			parent = before
		}
		if err := v.doc.stampGeneration(parent); err != nil {
			return err
		}
	}

	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		return fmt.Errorf("kinko: 鍵を組み立てられません: %w", err)
	}
	if testScryptWorkFactor > 0 {
		recipient.SetWorkFactor(testScryptWorkFactor)
	}

	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, recipient)
	if err != nil {
		return fmt.Errorf("kinko: 暗号化を開始できません: %w", err)
	}
	v.doc.Version = FormatVersion
	if err := json.NewEncoder(w).Encode(v.doc); err != nil {
		return fmt.Errorf("kinko: 中身を書き出せません: %w", err)
	}
	// Close で暗号の終端が書かれる。忘れると復号できないファイルができる。
	if err := w.Close(); err != nil {
		return fmt.Errorf("kinko: 暗号化を完了できません: %w", err)
	}

	nextSnapshot := sha256.Sum256(buf.Bytes())
	after := ""
	v.notices = nil
	if store != nil {
		// Keep the generations within capacity. Prune unprotected old ones first;
		// if that is not enough, stop before changing the vault.
		used, err := store.usage()
		if err != nil {
			return err
		}
		if used+int64(buf.Len()) > generationCapacity {
			live := ""
			if current != nil {
				live = hashHex(current)
			}
			if err := store.prune(live, time.Now(), v.unsentKeeper()); err != nil {
				return err
			}
			if used, err = store.usage(); err != nil {
				return err
			}
			if used+int64(buf.Len()) > generationCapacity {
				return ErrGenerationsFull
			}
		}
		// Stored as a candidate (no committed marker) until the vault is replaced.
		after, err = store.put(buf.Bytes())
		if err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".kinko-*.tmp")
	if err != nil {
		return fmt.Errorf("kinko: 一時ファイルを作れません: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		// 置き換えが成功していれば、この Remove は対象が無いので何もしない。
		_ = os.Remove(tmpName)
	}()

	// 本人以外に読ませない。Windows では ACL が優先されるが、
	// Linux / macOS では効く。
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, os.ErrInvalid) {
		_ = tmp.Close()
		return fmt.Errorf("kinko: 一時ファイルの権限を設定できません: %w", err)
	}
	if _, err := io.Copy(tmp, &buf); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kinko: 一時ファイルへ書けません: %w", err)
	}
	// ディスクへ落としてから置き換える。落とす前に rename すると、
	// 電源断で「名前はあるが中身が空」になり得る。
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kinko: 一時ファイルを保存できません: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("kinko: 一時ファイルを閉じられません: %w", err)
	}

	if v.loaded {
		if err := replace(tmpName, v.path); err != nil {
			return fmt.Errorf("kinko: 保管庫を置き換えられません: %w", err)
		}
	} else {
		// Link publishes a complete encrypted file only if the name is absent.
		// Unlike Stat + Rename it cannot overwrite even an uncoordinated creator.
		if err := os.Link(tmpName, v.path); err != nil {
			return fmt.Errorf("kinko: 新しい保管庫を公開できません: %w", err)
		}
	}
	v.snapshot = nextSnapshot
	v.loaded = true
	if store != nil {
		// The change is already saved. A failure here only leaves the new
		// generation looking like an interrupted candidate; the next save marks
		// it committed (see the "before" step above), so it is not an error.
		_ = store.markCommitted(after)
		// Retention is best effort: the change is saved even if pruning fails,
		// and the next save tries again.
		if err := store.prune(after, time.Now(), v.unsentKeeper()); err != nil {
			v.notices = append(v.notices, "kinko: 古い世代の整理に失敗しました（変更は保存済み。次の保存で再試行します）")
		}
		if used, err := store.usage(); err == nil && float64(used) > generationWarnRatio*float64(generationCapacity) {
			v.notices = append(v.notices, fmt.Sprintf(
				"kinko: 世代の保存領域が上限の %d%% を超えています。上限に達すると変更できなくなります",
				int(generationWarnRatio*100)))
		}
	}
	return nil
}

const vaultIDBytes = 16

// testScryptWorkFactor is 0 in production, which keeps age's default work
// factor. Only this package's tests lower it (in TestMain) so that the many
// save/open round trips stay within the test timeout under -race. It is not
// reachable from configuration or the environment.
var testScryptWorkFactor int

func validVaultID(id string) bool { return ValidID(id) }

// ValidID reports whether id has the shape kinko uses for vault_id: a
// lowercase or uppercase 32-character hex string. OS unlock providers use
// this instead of keeping their own copy so the format only needs updating
// in one place.
func ValidID(id string) bool {
	if len(id) != vaultIDBytes*2 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

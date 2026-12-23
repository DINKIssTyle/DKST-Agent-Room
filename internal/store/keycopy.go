package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

// Authentication still uses users.hash. A separate encrypted copy is only
// accessible through the desktop admin handler, never through the PWA.
func KeyCipher(dir string, create bool) cipher.AEAD {
	path := filepath.Join(dir, "key-copy.bin")
	key, err := os.ReadFile(path)
	if create && errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		_, err = rand.Read(key)
		Must(err)
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		Must(e)
		_, err = f.Write(key)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			os.Remove(path)
			panic(Failure{500, "키 보관 파일 저장 실패"})
		}
	}
	Require(err == nil && len(key) == 32, 409, "키 보관 파일을 확인하세요. 기존 로그인 키는 계속 유효합니다.")
	block, e := aes.NewCipher(key)
	Must(e)
	aead, e := cipher.NewGCMWithRandomNonce(block)
	Must(e)
	return aead
}

func SaveKeyCopy(dir string, t Tx, id int, key string) {
	sealed := KeyCipher(dir, true).Seal(nil, nil, []byte(key), []byte(strconv.Itoa(id)))
	t.Run("insert or replace into key_copies(uid,sealed) values(?,?)", id, sealed)
}

func CopyKey(dir string, t Tx, id int, original string, writeClipboard func(string) bool) {
	row := t.One("select u.hash,c.sealed from users u left join key_copies c on c.uid=u.id where u.id=? and u.active and u.hash is not null", id)
	Require(row != nil, 404, "사용 가능한 API 키가 없습니다.")
	sealed, ok := row["sealed"].([]byte)
	if !ok {
		Require(original != "" && Digest(original) == row.Str("hash"), 400, "입력한 키가 이 참여자의 현재 API 키와 일치하지 않습니다.")
		SaveKeyCopy(dir, t, id, original)
	} else {
		raw, err := KeyCipher(dir, false).Open(nil, nil, sealed, []byte(strconv.Itoa(id)))
		Require(err == nil && Digest(string(raw)) == row.Str("hash"), 409, "저장된 키를 확인할 수 없습니다. 키 보관 파일을 확인하세요.")
		original = string(raw)
	}
	Require(writeClipboard != nil && writeClipboard(original), 500, "클립보드에 복사하지 못했습니다.")
}

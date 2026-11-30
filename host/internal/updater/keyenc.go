package updater

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	scryptN = 32768
	scryptR = 8
	scryptP = 1
)

type encryptedKeyFile struct {
	V     int    `json:"v"`
	KDF   string `json:"kdf"`
	N     int    `json:"n"`
	R     int    `json:"r"`
	P     int    `json:"p"`
	Salt  string `json:"salt"`
	Nonce string `json:"nonce"`
	CT    string `json:"ct"`
}

// IsEncryptedReleaseKey reports whether raw is a password-encrypted release key JSON document.
func IsEncryptedReleaseKey(raw []byte) bool {
	trimmed := strings.TrimSpace(string(raw))
	return strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"kdf"`)
}

// EncryptReleaseKey encrypts a base64 Ed25519 private key using scrypt + AES-256-GCM.
func EncryptReleaseKey(privB64, passphrase string) ([]byte, error) {
	privB64 = strings.TrimSpace(privB64)
	privBytes, err := base64.StdEncoding.DecodeString(privB64)
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key")
	}
	if len(passphrase) < 8 {
		return nil, errors.New("mật khẩu bảo vệ khoá phát hành phải dài ít nhất 8 ký tự")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := scrypt.Key([]byte(passphrase), salt, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, []byte(privB64), []byte("miniremote-release-key-v1"))

	doc := encryptedKeyFile{
		V:     1,
		KDF:   "scrypt",
		N:     scryptN,
		R:     scryptR,
		P:     scryptP,
		Salt:  base64.StdEncoding.EncodeToString(salt),
		Nonce: base64.StdEncoding.EncodeToString(nonce),
		CT:    base64.StdEncoding.EncodeToString(ct),
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// DecryptReleaseKey decrypts a password-encrypted release key JSON file and returns the base64 Ed25519 private key.
func DecryptReleaseKey(raw []byte, passphrase string) (string, error) {
	if !IsEncryptedReleaseKey(raw) {
		return strings.TrimSpace(string(raw)), nil
	}
	if passphrase == "" {
		return "", errors.New("khoá phát hành đã được mã hoá — cần nhập mật khẩu")
	}
	var doc encryptedKeyFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("đọc tệp khoá mã hoá thất bại: %w", err)
	}
	if doc.V != 1 || doc.KDF != "scrypt" {
		return "", fmt.Errorf("định dạng khoá mã hoá không hỗ trợ (v=%d kdf=%s)", doc.V, doc.KDF)
	}
	salt, err := base64.StdEncoding.DecodeString(doc.Salt)
	if err != nil {
		return "", errors.New("salt không hợp lệ")
	}
	nonce, err := base64.StdEncoding.DecodeString(doc.Nonce)
	if err != nil {
		return "", errors.New("nonce không hợp lệ")
	}
	ct, err := base64.StdEncoding.DecodeString(doc.CT)
	if err != nil {
		return "", errors.New("ciphertext không hợp lệ")
	}
	key, err := scrypt.Key([]byte(passphrase), salt, doc.N, doc.R, doc.P, 32)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte("miniremote-release-key-v1"))
	if err != nil {
		return "", errors.New("sai mật khẩu giải mã khoá phát hành")
	}
	privB64 := strings.TrimSpace(string(plain))
	privBytes, err := base64.StdEncoding.DecodeString(privB64)
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		return "", errors.New("nội dung khoá sau giải mã không hợp lệ")
	}
	return privB64, nil
}

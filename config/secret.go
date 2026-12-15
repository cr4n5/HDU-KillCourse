package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	secretPrefix = "enc:v1:"
	keyFileName  = ".hdu-killcourse.key"
	keySize      = 32
)

type secretField struct {
	aad   string
	value *string
}

func (cfg *Config) secretFields() []secretField {
	return []secretField{
		{aad: "cas_login.password", value: &cfg.CasLogin.Password},
		{aad: "newjw_login.password", value: &cfg.NewjwLogin.Password},
		{aad: "smtp_email.password", value: &cfg.SmtpEmail.Password},
		{aad: "cookies.JSESSIONID", value: &cfg.Cookies.JSESSIONID},
		{aad: "cookies.route", value: &cfg.Cookies.Route},
	}
}

func (cfg *Config) hasPlaintextSecrets() bool {
	for _, field := range cfg.secretFields() {
		value := *field.value
		if value != "" && !strings.HasPrefix(value, secretPrefix) {
			return true
		}
	}
	return false
}

func (cfg *Config) decryptSecrets() error {
	for _, field := range cfg.secretFields() {
		plain, err := openSecret(*field.value, field.aad)
		if err != nil {
			return err
		}
		*field.value = plain
	}
	return nil
}

func (cfg *Config) encryptSecrets() error {
	for _, field := range cfg.secretFields() {
		encrypted, err := sealSecret(*field.value, field.aad)
		if err != nil {
			return fmt.Errorf("加密 %s 失败: %w", field.aad, err)
		}
		*field.value = encrypted
	}
	return nil
}

func maskSecret(value string) string {
	if value == "" {
		return ""
	}
	return "******"
}

func sealSecret(plainText, aad string) (string, error) {
	if plainText == "" {
		return "", nil
	}

	key, err := loadKey(true)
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

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plainText), []byte(aad))
	return secretPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func openSecret(value, aad string) (string, error) {
	if value == "" || !strings.HasPrefix(value, secretPrefix) {
		return value, nil
	}

	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, secretPrefix))
	if err != nil {
		return "", fmt.Errorf("凭据 %s 格式损坏", aad)
	}
	key, err := loadKey(false)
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
	if len(payload) < gcm.NonceSize() {
		return "", fmt.Errorf("凭据 %s 格式损坏", aad)
	}
	nonce, ciphertext := payload[:gcm.NonceSize()], payload[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, []byte(aad))
	if err != nil {
		return "", fmt.Errorf("凭据 %s 解密失败：密钥不匹配或配置被篡改", aad)
	}
	return string(plain), nil
}

// loadKey loads the local master key. When create is true and the key file does
// not exist, a new random key is generated with 0600 permissions.
func loadKey(create bool) ([]byte, error) {
	raw, err := os.ReadFile(keyFileName)
	if err == nil {
		if err := os.Chmod(keyFileName, 0600); err != nil {
			return nil, err
		}
		key, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if decodeErr != nil || len(key) != keySize {
			return nil, fmt.Errorf("密钥文件 %s 无效", keyFileName)
		}
		return key, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	if !create {
		return nil, fmt.Errorf("密钥文件 %s 不存在，无法解密已有凭据", keyFileName)
	}

	key := make([]byte, keySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(key) + "\n"
	if err := os.WriteFile(keyFileName, []byte(encoded), 0600); err != nil {
		return nil, err
	}
	if err := os.Chmod(keyFileName, 0600); err != nil {
		return nil, err
	}
	return key, nil
}

package vault

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

var (
	magicHeader   = []byte("SOSMED1\x00")
	ErrBadFormat  = errors.New("invalid cookie vault format")
	ErrBadPass    = errors.New("wrong password or corrupted vault")
	ErrNoCookies  = errors.New("no cookie files found")
)

const (
	saltLen       = 16
	fernetVersion = 0x80
)

func deriveKey(password string, salt []byte) (signingKey, encKey []byte, err error) {
	raw, err := scrypt.Key([]byte(password), salt, 1<<15, 8, 1, 32)
	if err != nil {
		return nil, nil, err
	}
	// Fernet splits the 32-byte key into 16-byte HMAC signing key + 16-byte AES-128 key.
	return raw[:16], raw[16:], nil
}

func fernetEncrypt(plaintext, signingKey, encKey []byte) ([]byte, error) {
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}

	padded := pkcs7Pad(plaintext, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	// version (1) || timestamp (8) || iv (16) || ciphertext
	body := make([]byte, 0, 1+8+len(iv)+len(ciphertext)+sha256.Size)
	body = append(body, fernetVersion)
	ts := make([]byte, 8)
	binary.BigEndian.PutUint64(ts, uint64(time.Now().Unix()))
	body = append(body, ts...)
	body = append(body, iv...)
	body = append(body, ciphertext...)

	mac := hmac.New(sha256.New, signingKey)
	mac.Write(body)
	body = append(body, mac.Sum(nil)...)

	token := make([]byte, base64.URLEncoding.EncodedLen(len(body)))
	base64.URLEncoding.Encode(token, body)
	return token, nil
}

func fernetDecrypt(token, signingKey, encKey []byte) ([]byte, error) {
	raw := make([]byte, base64.URLEncoding.DecodedLen(len(token)))
	n, err := base64.URLEncoding.Decode(raw, bytes.TrimSpace(token))
	if err != nil {
		return nil, ErrBadPass
	}
	raw = raw[:n]
	// Minimum: version(1) + ts(8) + iv(16) + block(16) + hmac(32) = 73
	if len(raw) < 1+8+aes.BlockSize+aes.BlockSize+sha256.Size || raw[0] != fernetVersion {
		return nil, ErrBadPass
	}

	payloadEnd := len(raw) - sha256.Size
	body := raw[:payloadEnd]
	givenMAC := raw[payloadEnd:]

	mac := hmac.New(sha256.New, signingKey)
	mac.Write(body)
	if !hmac.Equal(mac.Sum(nil), givenMAC) {
		return nil, ErrBadPass
	}

	iv := body[9 : 9+aes.BlockSize]
	ciphertext := body[9+aes.BlockSize:]
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, ErrBadPass
	}

	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	plaintext := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plaintext, ciphertext)
	return pkcs7Unpad(plaintext, aes.BlockSize)
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, ErrBadPass
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > blockSize || pad > len(data) {
		return nil, ErrBadPass
	}
	for i := len(data) - pad; i < len(data); i++ {
		if int(data[i]) != pad {
			return nil, ErrBadPass
		}
	}
	return data[:len(data)-pad], nil
}

func decryptPayload(vaultPath, password string) ([]byte, error) {
	raw, err := os.ReadFile(vaultPath)
	if err != nil {
		return nil, err
	}
	headerLen := len(magicHeader) + saltLen
	if len(raw) <= headerLen || !bytes.HasPrefix(raw, magicHeader) {
		return nil, fmt.Errorf("%w: %s", ErrBadFormat, vaultPath)
	}
	salt := raw[len(magicHeader):headerLen]
	token := raw[headerLen:]
	signingKey, encKey, err := deriveKey(password, salt)
	if err != nil {
		return nil, err
	}
	return fernetDecrypt(token, signingKey, encKey)
}

// Lock packs cookieDir files into an encrypted vault file wire-compatible with Python sosmed.
func Lock(cookieDir, vaultPath, password string) (int, error) {
	entries, err := os.ReadDir(cookieDir)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		names = append(names, e.Name())
	}
	if len(names) == 0 {
		return 0, fmt.Errorf("%w in %s", ErrNoCookies, cookieDir)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		p := filepath.Join(cookieDir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			return 0, err
		}
		hdr := &tar.Header{
			Name: name,
			Mode: 0o600,
			Size: int64(len(data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return 0, err
		}
		if _, err := tw.Write(data); err != nil {
			return 0, err
		}
	}
	if err := tw.Close(); err != nil {
		return 0, err
	}
	if err := gz.Close(); err != nil {
		return 0, err
	}

	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return 0, err
	}
	signingKey, encKey, err := deriveKey(password, salt)
	if err != nil {
		return 0, err
	}
	token, err := fernetEncrypt(buf.Bytes(), signingKey, encKey)
	if err != nil {
		return 0, err
	}

	if err := os.MkdirAll(filepath.Dir(vaultPath), 0o755); err != nil {
		return 0, err
	}
	out := make([]byte, 0, len(magicHeader)+len(salt)+len(token))
	out = append(out, magicHeader...)
	out = append(out, salt...)
	out = append(out, token...)
	if err := os.WriteFile(vaultPath, out, 0o600); err != nil {
		return 0, err
	}
	return len(names), nil
}

// UnlockToMemory decrypts vaultPath purely in memory, returning {filename: content}.
func UnlockToMemory(vaultPath, password string) (map[string]string, error) {
	payload, err := decryptPayload(vaultPath, password)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	result := make(map[string]string)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		result[filepath.Base(hdr.Name)] = string(data)
	}
	return result, nil
}

// Unlock decrypts vaultPath into cookieDir on disk.
func Unlock(vaultPath, cookieDir, password string) (int, error) {
	files, err := UnlockToMemory(vaultPath, password)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(cookieDir, 0o700); err != nil {
		return 0, err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(cookieDir, name), []byte(content), 0o600); err != nil {
			return 0, err
		}
	}
	return len(files), nil
}

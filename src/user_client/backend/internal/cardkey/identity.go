package cardkey

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const deviceIdentityVersion = 1

// DeviceIdentity is the decrypted in-memory Ed25519 identity.
type DeviceIdentity struct {
	Version    int    `json:"version"`
	DeviceID   string `json:"device_id"`
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
}

type identityDiskV1 struct {
	V    int    `json:"v"`
	Blob string `json:"blob"`
}

func IdentityPath(exeDir string) string { return filepath.Join(exeDir, "device_identity.json") }

func deviceID(publicKey ed25519.PublicKey) string {
	sum := sha256.Sum256(publicKey)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func newDeviceIdentity() (*DeviceIdentity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &DeviceIdentity{Version: deviceIdentityVersion, DeviceID: deviceID(pub),
		PublicKey: base64.StdEncoding.EncodeToString(pub), PrivateKey: base64.StdEncoding.EncodeToString(priv)}, nil
}

func (d *DeviceIdentity) keys() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, err := base64.StdEncoding.DecodeString(d.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, nil, errors.New("设备公钥损坏")
	}
	priv, err := base64.StdEncoding.DecodeString(d.PrivateKey)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return nil, nil, errors.New("设备私钥损坏")
	}
	if d.Version != deviceIdentityVersion || d.DeviceID != deviceID(pub) || !ed25519.PublicKey(priv[32:]).Equal(ed25519.PublicKey(pub)) {
		return nil, nil, errors.New("设备身份校验失败")
	}
	return ed25519.PublicKey(pub), ed25519.PrivateKey(priv), nil
}

func saveDeviceIdentity(exeDir string, identity *DeviceIdentity) error {
	if _, _, err := identity.keys(); err != nil {
		return err
	}
	inner, err := json.Marshal(identity)
	if err != nil {
		return err
	}
	blob, err := protect(inner)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(identityDiskV1{V: 1, Blob: base64.StdEncoding.EncodeToString(blob)}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(IdentityPath(exeDir), data, 0o600)
}

// LoadDeviceIdentity loads an existing identity. It never regenerates damaged/undecryptable data.
func LoadDeviceIdentity(exeDir string) (*DeviceIdentity, error) {
	data, err := os.ReadFile(IdentityPath(exeDir))
	if err != nil {
		return nil, err
	}
	var env identityDiskV1
	if err := json.Unmarshal(data, &env); err != nil || env.V != 1 || env.Blob == "" {
		return nil, errors.New("设备身份文件损坏")
	}
	blob, err := base64.StdEncoding.DecodeString(env.Blob)
	if err != nil {
		return nil, errors.New("设备身份文件损坏")
	}
	plain, err := unprotect(blob)
	if err != nil {
		return nil, errors.New("设备身份解密失败")
	}
	var identity DeviceIdentity
	if err := json.Unmarshal(plain, &identity); err != nil {
		return nil, errors.New("设备身份文件损坏")
	}
	if _, _, err := identity.keys(); err != nil {
		return nil, err
	}
	return &identity, nil
}

// LoadOrCreateDeviceIdentity creates only when the file is absent.
func LoadOrCreateDeviceIdentity(exeDir string) (*DeviceIdentity, error) {
	identity, err := LoadDeviceIdentity(exeDir)
	if err == nil {
		return identity, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	identity, err = newDeviceIdentity()
	if err != nil {
		return nil, err
	}
	if err := saveDeviceIdentity(exeDir, identity); err != nil {
		return nil, err
	}
	return identity, nil
}

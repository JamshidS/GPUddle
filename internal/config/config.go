// Package config stores cluster identity and credentials on disk.
package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const joinPrefix = "gpuddle1_"

// Client is what a machine needs to reach and trust a coordinator.
type Client struct {
	Addr        string `json:"addr"`
	Token       string `json:"token"`
	Fingerprint string `json:"fingerprint"` // SHA-256 of the coordinator certificate
}

// Server is the coordinator's own identity.
type Server struct {
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
	Token   string `json:"token"`
}

// Dir is the config directory; GPUDDLE_HOME overrides it.
func Dir() (string, error) {
	if d := os.Getenv("GPUDDLE_HOME"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "gpuddle"), nil
}

// CacheDir holds job files that can be recreated or expire.
func CacheDir() (string, error) {
	if d := os.Getenv("GPUDDLE_HOME"); d != "" {
		return filepath.Join(d, "cache"), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "gpuddle"), nil
}

func load(name string, v any) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func save(name string, v any) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), b, 0o600)
}

func LoadClient() (Client, error) {
	var c Client
	err := load("client.json", &c)
	if errors.Is(err, fs.ErrNotExist) {
		return c, errors.New("this machine has not joined a cluster; run `gpuddle join <code>` first")
	}
	return c, err
}

func SaveClient(c Client) error { return save("client.json", c) }

// JoinCode packs the client config into one copy-pasteable string. It contains
// the cluster secret.
func (c Client) JoinCode() string {
	b, _ := json.Marshal(c)
	return joinPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func ParseJoinCode(s string) (Client, error) {
	var c Client
	raw, ok := strings.CutPrefix(strings.TrimSpace(s), joinPrefix)
	if !ok {
		return c, errors.New("not a gpuddle join code")
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return c, errors.New("join code is damaged or incomplete")
	}
	if err := json.Unmarshal(b, &c); err != nil || c.Addr == "" || c.Token == "" || c.Fingerprint == "" {
		return c, errors.New("join code is damaged or incomplete")
	}
	return c, nil
}

// LoadOrCreateServer returns the coordinator identity, generating it once.
func LoadOrCreateServer() (Server, error) {
	var s Server
	err := load("server.json", &s)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	if s, err = NewServer(); err != nil {
		return s, err
	}
	return s, save("server.json", s)
}

func NewServer() (Server, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Server{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return Server{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "gpuddle coordinator"},
		NotBefore:    time.Now().Add(-24 * time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return Server{}, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Server{}, err
	}
	return Server{
		CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
		Token:   randomHex(32),
	}, nil
}

func (s Server) Certificate() (tls.Certificate, error) {
	return tls.X509KeyPair([]byte(s.CertPEM), []byte(s.KeyPEM))
}

// ClientFor builds the config that lets a machine join at addr.
func (s Server) ClientFor(addr string) (Client, error) {
	cert, err := s.Certificate()
	if err != nil {
		return Client{}, err
	}
	return Client{Addr: addr, Token: s.Token, Fingerprint: Fingerprint(cert.Certificate[0])}, nil
}

func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// NodeID returns a stable random ID for this machine.
func NodeID() (string, error) {
	var id string
	err := load("node.json", &id)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return id, err
	}
	id = randomHex(8)
	return id, save("node.json", id)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}

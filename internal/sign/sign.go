// Package sign creates and checks Ed25519 signatures for ADPM archives.
//
// Threats: a package changed after it was signed, a signature from a key that
// is not in the trusted-key directory, a swapped key id, a non-canonical or
// expired expiry, and an oversized or malformed signature file. It does not
// revoke a key except by its removal from the trust store, and it refuses a
// private key that group or other users can read.
package sign

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	Algorithm  = "ed25519"
	Version    = 1
	SigSuffix  = ".adpmsig"
	maxDocSize = 16 * 1024
	maxComment = 256
	maxKeys    = 1000
)

// Result identifies a signer without exposing key bytes.
type Result struct {
	KeyID   string
	Comment string
	Path    string
}

// Key is an Ed25519 signing key. Private is empty for a public key.
type Key struct {
	id      string
	comment string
	public  ed25519.PublicKey
	private ed25519.PrivateKey
	stored  string
}

// ID is the SHA-256 fingerprint of the raw public key.
func (k *Key) ID() string {
	if k == nil {
		return ""
	}
	return k.id
}

// Generate creates a new signing key. comment is stored with the public key
// and must be a single line of at most 256 bytes.
func Generate(comment string) (*Key, error) {
	if err := validateComment(comment); err != nil {
		return nil, err
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate signing key: %w", err)
	}
	return &Key{id: fingerprint(public), comment: comment, public: public, private: private}, nil
}

// WritePrivate stores the key with mode 0600 and refuses to replace an existing file.
func WritePrivate(path string, key *Key) error {
	if key == nil || len(key.private) != ed25519.PrivateKeySize {
		return fmt.Errorf("private key is missing")
	}
	doc := privateDoc{
		Version: Version, Algorithm: Algorithm, KeyID: key.id,
		PublicKey: b64(key.public), PrivateKey: b64(key.private), Comment: key.comment,
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writeNew(path, append(encoded, '\n'), 0o600)
}

// WritePublic stores the public half of a key.
func WritePublic(path string, key *Key) error {
	if key == nil || len(key.public) != ed25519.PublicKeySize {
		return fmt.Errorf("public key is missing")
	}
	encoded, err := json.MarshalIndent(publicDocFrom(key), "", "  ")
	if err != nil {
		return err
	}
	return writeNew(path, append(encoded, '\n'), 0o644)
}

// Sign writes a detached signature and a SHA-256 sidecar for archive.
// A zero expires means the signature does not expire. A non-zero expires is
// stored as canonical UTC RFC3339 and is covered by the signature.
func Sign(archive, privatePath, sigPath string, expires time.Time) error {
	key, err := LoadPrivate(privatePath)
	if err != nil {
		return err
	}
	digest, err := hashFile(archive)
	if err != nil {
		return err
	}
	expiry := ""
	if !expires.IsZero() {
		expiry = expires.UTC().Format(time.RFC3339)
		if _, _, err := canonicalExpiry(expiry); err != nil {
			return err
		}
	}
	sig := ed25519.Sign(key.private, signedPayload(digest[:], key.public, expiry))
	doc := signatureDoc{
		Version: Version, Algorithm: Algorithm, Hash: "sha256",
		KeyID: key.id, PublicKey: b64(key.public), SHA256: hex.EncodeToString(digest[:]),
		Signature: b64(sig), Expires: expiry,
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if sigPath == "" {
		sigPath = archive + SigSuffix
	}
	if err := writeFile(sigPath, append(encoded, '\n'), 0o644); err != nil {
		return err
	}
	line := doc.SHA256 + "  " + filepath.Base(archive) + "\n"
	return writeFile(archive+".sha256", []byte(line), 0o644)
}

// Verify checks that archive matches sigPath and that the signer is in one of
// dirs. Missing directories are skipped. A directory that exists but is
// unreadable or writable by group or others is an error.
func Verify(archive, sigPath string, dirs []string, now time.Time) (Result, error) {
	if sigPath == "" {
		sigPath = archive + SigSuffix
	}
	doc, err := readSignature(sigPath)
	if err != nil {
		return Result{}, err
	}
	if doc.Version != Version {
		return Result{}, fmt.Errorf("unsupported signature version")
	}
	if doc.Algorithm != Algorithm || doc.Hash != "sha256" {
		return Result{}, fmt.Errorf("unsupported signature algorithm")
	}
	pubRaw, err := decodeFixed(doc.PublicKey, ed25519.PublicKeySize)
	if err != nil {
		return Result{}, fmt.Errorf("invalid public key")
	}
	sigRaw, err := decodeFixed(doc.Signature, ed25519.SignatureSize)
	if err != nil {
		return Result{}, fmt.Errorf("invalid signature")
	}
	pub := ed25519.PublicKey(pubRaw)
	if !idMatches(pub, doc.KeyID) {
		return Result{}, fmt.Errorf("key id does not match public key")
	}
	expiry, expTime, err := canonicalExpiry(doc.Expires)
	if err != nil {
		return Result{}, err
	}
	digest, err := hashFile(archive)
	if err != nil {
		return Result{}, err
	}
	claimed, err := hex.DecodeString(doc.SHA256)
	if err != nil || len(claimed) != sha256.Size || subtle.ConstantTimeCompare(claimed, digest[:]) != 1 {
		return Result{}, fmt.Errorf("signature verification FAILED")
	}
	if !ed25519.Verify(pub, signedPayload(digest[:], pub, expiry), sigRaw) {
		return Result{}, fmt.Errorf("signature verification FAILED")
	}
	if !expTime.IsZero() && !now.Before(expTime) {
		return Result{}, fmt.Errorf("signature expired")
	}
	trusted, err := LoadTrusted(dirs)
	if err != nil {
		return Result{}, err
	}
	for _, key := range trusted {
		if subtle.ConstantTimeCompare(key.public, pub) == 1 {
			return Result{KeyID: key.id, Comment: key.comment, Path: key.stored}, nil
		}
	}
	return Result{}, fmt.Errorf("signer %s is not trusted", doc.KeyID)
}

// LoadPrivate reads a private key file. The file must be a regular file and,
// except on Windows, must not be readable by group or others.
func LoadPrivate(path string) (*Key, error) {
	data, err := readDoc(path, true)
	if err != nil {
		return nil, err
	}
	var doc privateDoc
	if err := unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	if doc.Version != Version || doc.Algorithm != Algorithm {
		return nil, fmt.Errorf("unsupported private key")
	}
	if err := validateComment(doc.Comment); err != nil {
		return nil, err
	}
	pubRaw, err := decodeFixed(doc.PublicKey, ed25519.PublicKeySize)
	if err != nil {
		return nil, fmt.Errorf("invalid public key")
	}
	privRaw, err := decodeFixed(doc.PrivateKey, ed25519.PrivateKeySize)
	if err != nil {
		return nil, fmt.Errorf("invalid private key")
	}
	priv := ed25519.PrivateKey(privRaw)
	pub := ed25519.PublicKey(pubRaw)
	derived, ok := priv.Public().(ed25519.PublicKey)
	if !ok || subtle.ConstantTimeCompare(derived, pub) != 1 || !idMatches(pub, doc.KeyID) {
		return nil, fmt.Errorf("private key does not match its public key")
	}
	return &Key{id: fingerprint(pub), comment: doc.Comment, public: pub, private: priv}, nil
}

// InstallTrusted copies a public key into dir using its fingerprint as the file name.
func InstallTrusted(publicPath, dir string) (Result, error) {
	key, err := loadPublic(publicPath, false)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Result{}, err
	}
	if err := checkDir(dir); err != nil {
		return Result{}, err
	}
	dest := filepath.Join(dir, key.id+".pub")
	if existing, err := loadPublic(dest, true); err == nil {
		if subtle.ConstantTimeCompare(existing.public, key.public) != 1 {
			return Result{}, fmt.Errorf("trusted key %s already exists with different contents", key.id)
		}
		return Result{KeyID: key.id, Comment: existing.comment, Path: dest}, nil
	} else if !os.IsNotExist(err) {
		return Result{}, err
	}
	encoded, err := json.MarshalIndent(publicDocFrom(key), "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err := writeNew(dest, append(encoded, '\n'), 0o644); err != nil {
		return Result{}, err
	}
	return Result{KeyID: key.id, Comment: key.comment, Path: dest}, nil
}

// LoadTrusted reads every *.pub file in dirs. A missing directory is skipped.
func LoadTrusted(dirs []string) ([]*Key, error) {
	var keys []*Key
	seen := map[string]*Key{}
	for _, dir := range unique(dirs) {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("trusted keys %s: %w", dir, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("trusted keys %s is not a directory", dir)
		}
		if err := checkDir(dir); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("trusted keys %s: %w", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".pub") {
				continue
			}
			if len(keys) >= maxKeys {
				return nil, fmt.Errorf("trusted key directory exceeds %d keys", maxKeys)
			}
			key, err := loadPublic(filepath.Join(dir, entry.Name()), true)
			if err != nil {
				return nil, err
			}
			if previous := seen[key.id]; previous != nil && subtle.ConstantTimeCompare(previous.public, key.public) != 1 {
				return nil, fmt.Errorf("trusted key %s has conflicting copies", key.id)
			}
			if seen[key.id] == nil {
				seen[key.id] = key
				keys = append(keys, key)
			}
		}
	}
	return keys, nil
}

// ListTrusted returns the public identity of each trusted key.
func ListTrusted(dirs []string) ([]Result, error) {
	keys, err := LoadTrusted(dirs)
	if err != nil {
		return nil, err
	}
	out := make([]Result, 0, len(keys))
	for _, key := range keys {
		out = append(out, Result{KeyID: key.id, Comment: key.comment, Path: key.stored})
	}
	return out, nil
}

// DefaultTrustDirs is the user view: an explicit directory, the system store,
// then ~/.adpm/keys.
func DefaultTrustDirs(home, configured string) []string {
	user := ""
	if home != "" {
		user = filepath.Join(home, ".adpm", "keys")
	}
	return unique([]string{configured, "/etc/adpm/keys", user})
}

// SystemTrustDirs is the root install view and does not include a home directory.
func SystemTrustDirs(configured string) []string {
	return unique([]string{configured, "/etc/adpm/keys"})
}

func signedPayload(digest, pub []byte, expires string) []byte {
	if expires == "" {
		expires = "-"
	}
	return []byte("ADPM-SIG-v1\nhash=sha256\ndigest=" + hex.EncodeToString(digest) +
		"\nkey=" + hex.EncodeToString(pub) + "\nexpires=" + expires + "\n")
}

func fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

func idMatches(pub ed25519.PublicKey, id string) bool {
	want := sha256.Sum256(pub)
	got, err := hex.DecodeString(id)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	return subtle.ConstantTimeCompare(want[:], got) == 1
}

func canonicalExpiry(value string) (string, time.Time, error) {
	if value == "" {
		return "", time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("invalid signature expiry")
	}
	canon := parsed.UTC().Format(time.RFC3339)
	if canon != value {
		return "", time.Time{}, fmt.Errorf("signature expiry must be UTC RFC3339")
	}
	return canon, parsed, nil
}

func validateComment(comment string) error {
	if len(comment) > maxComment {
		return fmt.Errorf("comment exceeds %d bytes", maxComment)
	}
	if strings.ContainsAny(comment, "\r\n") {
		return fmt.Errorf("comment must be a single line")
	}
	return nil
}

type privateDoc struct {
	Version    int    `json:"version"`
	Algorithm  string `json:"algorithm"`
	KeyID      string `json:"key_id"`
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
	Comment    string `json:"comment,omitempty"`
}

type publicDoc struct {
	Version   int    `json:"version"`
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
	Comment   string `json:"comment,omitempty"`
}

type signatureDoc struct {
	Version   int    `json:"version"`
	Algorithm string `json:"algorithm"`
	Hash      string `json:"hash"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
	Expires   string `json:"expires,omitempty"`
}

func publicDocFrom(key *Key) publicDoc {
	return publicDoc{
		Version: Version, Algorithm: Algorithm, KeyID: key.id,
		PublicKey: b64(key.public), Comment: key.comment,
	}
}

func b64(raw []byte) string {
	return base64.StdEncoding.EncodeToString(raw)
}

func decodeFixed(encoded string, size int) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != size {
		return nil, fmt.Errorf("invalid encoding")
	}
	return raw, nil
}

func unmarshal(data []byte, dest any) error {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data")
	}
	return nil
}

func readSignature(path string) (signatureDoc, error) {
	data, err := readDoc(path, false)
	if err != nil {
		return signatureDoc{}, err
	}
	var doc signatureDoc
	if err := unmarshal(data, &doc); err != nil {
		return signatureDoc{}, fmt.Errorf("parse signature: %w", err)
	}
	return doc, nil
}

func loadPublic(path string, trustStore bool) (*Key, error) {
	data, err := readDoc(path, false)
	if err != nil {
		return nil, err
	}
	if trustStore {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o022 != 0 {
			return nil, fmt.Errorf("trusted key %s is writable by group or others", path)
		}
	}
	var doc publicDoc
	if err := unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}
	if doc.Version != Version || doc.Algorithm != Algorithm {
		return nil, fmt.Errorf("unsupported public key")
	}
	if err := validateComment(doc.Comment); err != nil {
		return nil, err
	}
	pubRaw, err := decodeFixed(doc.PublicKey, ed25519.PublicKeySize)
	if err != nil {
		return nil, fmt.Errorf("invalid public key")
	}
	pub := ed25519.PublicKey(pubRaw)
	if !idMatches(pub, doc.KeyID) {
		return nil, fmt.Errorf("key id does not match public key")
	}
	key := &Key{id: fingerprint(pub), comment: doc.Comment, public: pub}
	key.stored = path
	return key, nil
}

func readDoc(path string, private bool) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxDocSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, maxDocSize)
	}
	if private && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("private key %s is readable by group or others", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxDocSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDocSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, maxDocSize)
	}
	return data, nil
}

func hashFile(path string) ([32]byte, error) {
	var digest [32]byte
	file, err := os.Open(path)
	if err != nil {
		return digest, err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return digest, err
	}
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}

func writeNew(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	return finishWrite(file, path, data, mode)
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	return finishWrite(file, path, data, mode)
}

func finishWrite(file *os.File, path string, data []byte, mode os.FileMode) error {
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("%w (removing partial file: %v)", writeErr, err)
		}
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return nil
}

func checkDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("trusted keys %s is not a directory", dir)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("trusted key directory %s is writable by group or others", dir)
	}
	return nil
}

func unique(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

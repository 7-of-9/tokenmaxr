package dictation

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/7-of-9/tokenmaxr/collector/internal/fleetshare"
)

// Settings are where dictations go: the voice project's storage account and
// container, a create-only SAS for it, and the X25519 public key of the
// machine that opens them. The SAS is a secret (it reaches the machines only
// sealed with the fleet key, and is never logged); the key is not.
type Settings struct {
	StorageAccount string `json:"storageAccount"`
	Container      string `json:"container"`
	SAS            string `json:"sas"`
	RecipientPub   string `json:"recipientPub"`
}

var (
	accountRE   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	containerRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9]|-[a-z0-9]){2,62}$`)
)

// Valid checks the settings' shape; the reason never holds the SAS.
func (s Settings) Valid() error {
	switch {
	case !accountRE.MatchString(s.StorageAccount):
		return errors.New("storageAccount is not a storage account name")
	case !containerRE.MatchString(s.Container):
		return errors.New("container is not a container name")
	case s.SAS == "" || len(s.SAS) > 2048 || strings.ContainsAny(s.SAS, " \t\r\n#") || !strings.Contains(s.SAS, "sig="):
		return errors.New("sas is not a shared access signature")
	}
	if _, err := s.recipient(); err != nil {
		return err
	}
	return nil
}

func (s Settings) recipient() ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s.RecipientPub))
	if err == nil {
		_, err = ecdh.X25519().NewPublicKey(b)
	}
	if err != nil {
		return nil, errors.New("recipientPub is not a base64 X25519 public key")
	}
	return b, nil
}

// ShareInfo labels the settings' fleet share: its key and associated data
// differ from the GitHub sign-in's.
const ShareInfo = "tokenmaxr fleet dictation v1"

type share struct {
	V int `json:"v"`
	Settings
}

// SealShare seals valid settings with the fleet key k for the server.
func SealShare(k []byte, s Settings) (string, error) {
	if err := s.Valid(); err != nil {
		return "", err
	}
	pt, err := json.Marshal(share{V: 1, Settings: s})
	if err != nil {
		return "", err
	}
	return fleetshare.SealBytes(k, ShareInfo, pt)
}

// OpenShare opens the fleet's share of the settings.
func OpenShare(k []byte, blob string) (Settings, error) {
	pt, err := fleetshare.OpenBytes(k, ShareInfo, blob)
	if err != nil {
		return Settings{}, err
	}
	var sh share
	if err := json.Unmarshal(pt, &sh); err != nil || sh.V != 1 {
		return Settings{}, errors.New("dictation: the fleet's share is not one this collector reads")
	}
	if err := sh.Settings.Valid(); err != nil {
		return Settings{}, errors.New("dictation: the fleet's share: " + err.Error())
	}
	return sh.Settings, nil
}

// Fingerprint identifies settings without revealing the SAS (an HMAC under
// the fleet key), so state.json can tell changed settings from the same.
func Fingerprint(k []byte, s Settings) string {
	m := hmac.New(sha256.New, k)
	m.Write([]byte(ShareInfo))
	b, _ := json.Marshal(s)
	m.Write(b)
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// ReadDrop reads the settings file the voice project drops on its own
// machine (inbox/dictation.json): the settings, or withdraw for a file that
// holds none ({} or {"withdraw": true}). The error never holds the SAS.
func ReadDrop(path string) (s Settings, withdraw bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return Settings{}, false, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16<<10))
	if err != nil {
		return Settings{}, false, errors.New("could not be read")
	}
	var d struct {
		Settings
		Withdraw bool `json:"withdraw"`
	}
	if err := json.Unmarshal(trimBOM(b), &d); err != nil {
		return Settings{}, false, errors.New("is not JSON")
	}
	if d.Withdraw || d.Settings == (Settings{}) {
		return Settings{}, true, nil
	}
	d.RecipientPub = strings.TrimSpace(d.RecipientPub)
	d.SAS = strings.TrimPrefix(strings.TrimSpace(d.SAS), "?")
	if err := d.Settings.Valid(); err != nil {
		return Settings{}, false, err
	}
	return d.Settings, false, nil
}

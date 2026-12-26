package integrations

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// config.PlatformCredentials.Validate must accept a Nagad key pair exactly when the Nagad adapter (wallet keyDER,
// parsePrivateKey, parsePublicKey) builds from it: a value that passes `gen-secrets.sh --check` and the container's
// start is never refused the first time billing builds the adapter, and nothing the adapter reads is refused at
// start. Every form an operator might paste is fed to both sides; the two must agree on each (D-1676; the adapter is
// module shield's, so this test is what holds the contract when either side changes).
func TestPlatformNagadKeysParseAsTheAdapterDoes(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 1024) // a throwaway pair, never a real key
	must.NoErr(t, err)
	privDER, _ := x509.MarshalPKCS8PrivateKey(k)
	pubDER, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalPKCS8PrivateKey(ec)
	ecPubDER, _ := x509.MarshalPKIXPublicKey(&ec.PublicKey)
	std := base64.StdEncoding.EncodeToString
	priv, pub := std(privDER), std(pubDER)
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}))
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	trailing := func(der []byte) []byte { return append(append([]byte{}, der...), 0) }
	forms := map[string][2]string{
		"base64 of the DER":                {priv, pub},
		"PEM blocks":                       {privPEM, pubPEM},
		"PEM private, base64 public":       {privPEM, pub},
		"blanks and CRLF around":           {" " + priv + "\r\n", "\t" + pub + "\n"},
		"PKCS#1 private key":               {std(x509.MarshalPKCS1PrivateKey(k)), pub},
		"PKCS#8 with trailing bytes":       {std(trailing(privDER)), pub},
		"PKCS#1 with trailing bytes":       {std(trailing(x509.MarshalPKCS1PrivateKey(k))), pub},
		"public key with trailing bytes":   {priv, std(trailing(pubDER))},
		"base64 of the PEM text":           {std([]byte(privPEM)), pub},
		"base64 of the public PEM text":    {priv, std([]byte(pubPEM))},
		"PEM on one line":                  {strings.ReplaceAll(privPEM, "\n", ""), pub},
		"URL alphabet":                     {base64.URLEncoding.EncodeToString(privDER), pub},
		"unpadded":                         {base64.RawStdEncoding.EncodeToString(privDER), pub},
		"unpadded, padding would be there": {base64.RawStdEncoding.EncodeToString(trailing(privDER)), pub},
		"inner space":                      {priv[:40] + " " + priv[40:], pub},
		"EC private key":                   {std(ecDER), pub},
		"EC public key":                    {priv, std(ecPubDER)},
		"PKCS#1 public key":                {priv, std(x509.MarshalPKCS1PublicKey(&k.PublicKey))},
		"keys swapped":                     {pub, priv},
		"not base64":                       {"not a key!", pub},
		"too short":                        {"QUJDREVG", pub},
		"empty public key":                 {priv, ""},
	}
	factory, ok := wallet.Adapters.Lookup("nagad")
	if !ok {
		t.Fatal("nagad adapter not registered")
	}
	accepted := 0
	for name, f := range forms {
		_, adapterErr := factory(ikit.Config{Name: "nagad", Credentials: map[string]string{"merchant_id": "683002007104225", "merchant_private_key": f[0], "pg_public_key": f[1]}})
		env := map[string]string{"OWLETLY_NAGAD_MERCHANT_ID": "683002007104225", "OWLETLY_NAGAD_PRIVATE_KEY": f[0], "OWLETLY_NAGAD_PG_PUBLIC_KEY": f[1]}
		_, configErr := config.FromLookup(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		if (adapterErr == nil) != (configErr == nil) {
			t.Errorf("%s: adapter err = %v, config err = %v; the two must agree", name, adapterErr, configErr)
		}
		if adapterErr == nil {
			accepted++
		}
	}
	if accepted < 5 { // the contract rows (DER base64, PEM, mixed, PKCS#1, blanks) are accepted; the rest refused
		t.Errorf("only %d forms accepted; the fixtures no longer exercise the contract", accepted)
	}
}

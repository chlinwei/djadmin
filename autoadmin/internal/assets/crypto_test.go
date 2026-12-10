package assets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"strings"
	"testing"

	db "autoadmin/internal/platform/database/generated"
)

func TestApplicationPasswordCredentialEncryptsAndPreservesItsMask(t *testing.T) {
	encryptor, err := newSecretEncryptor("", "test-key")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{encryptor: encryptor}
	name, password := "middleware", encryptedPrefix+"literal-password"
	input := CredentialInput{Name: &name, AuthType: credentialAuthApplicationPassword, Password: &password}
	insert, err := service.newCredentialParams(input)
	if err != nil {
		t.Fatal(err)
	}
	clear, err := encryptor.Decrypt(insert.Password.String)
	if err != nil || clear != password || insert.Password.String == password || insert.PrivateKey.Valid || insert.Username != "" || insert.Port != 0 {
		t.Fatal("application password was not encrypted and stored without SSH fields")
	}
	row := db.AssetsCredential{Password: insert.Password, AuthType: insert.AuthType}
	masked := credential(row).Password
	if masked == nil || *masked != secretMask {
		t.Fatal("credential response did not mask application password")
	}
	input.Password = masked
	retained, _, err := service.credentialParams(input, &row)
	if err != nil || retained != insert.Password {
		t.Fatal("editing with the mask did not retain the existing application password")
	}
	for _, invalid := range []CredentialInput{
		input,
		{Name: &name, AuthType: credentialAuthApplicationPassword},
		{Name: &name, AuthType: credentialAuthApplicationPassword, Password: &password, Username: "ssh"},
	} {
		if _, err = service.newCredentialParams(invalid); err != ErrInvalid {
			t.Fatalf("invalid application credential accepted: %v", err)
		}
	}
	if isSSHCredential(credentialAuthApplicationPassword) {
		t.Fatal("application credentials must not be accepted by SSH")
	}
}

func TestEncryptProducesFernetCompatibleToken(t *testing.T) {
	encryptor, err := newSecretEncryptor("", "django-secret")
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := encryptor.Encrypt("password-123")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.URLEncoding.DecodeString(strings.TrimPrefix(encrypted, encryptedPrefix))
	if err != nil {
		t.Fatal(err)
	}
	message, signature := decoded[:len(decoded)-sha256.Size], decoded[len(decoded)-sha256.Size:]
	mac := hmac.New(sha256.New, encryptor.key[:16])
	_, _ = mac.Write(message)
	if !hmac.Equal(signature, mac.Sum(nil)) {
		t.Fatal("invalid Fernet signature")
	}
	block, err := aes.NewCipher(encryptor.key[16:])
	if err != nil {
		t.Fatal(err)
	}
	plaintext := make([]byte, len(message)-25)
	cipher.NewCBCDecrypter(block, message[9:25]).CryptBlocks(plaintext, message[25:])
	padding := int(plaintext[len(plaintext)-1])
	if got := string(plaintext[:len(plaintext)-padding]); got != "password-123" {
		t.Fatalf("plaintext = %q", got)
	}
}

func TestSecretEncryptorDecryptRoundTripAndRejectsTampering(t *testing.T) {
	encryptor, err := NewSecretEncryptor("", "django-secret")
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := encryptor.Encrypt("password-123")
	if err != nil {
		t.Fatal(err)
	}
	decrypted, err := encryptor.Decrypt(encrypted)
	if err != nil {
		t.Fatal(err)
	}
	if decrypted != "password-123" {
		t.Fatalf("unexpected plaintext: %q", decrypted)
	}
	tampered := encrypted[:len(encrypted)-2] + "AA"
	if _, err = encryptor.Decrypt(tampered); err == nil {
		t.Fatal("expected tampered token rejection")
	}
}

func TestCredentialMasksSecrets(t *testing.T) {
	row := dbCredential("enc:v1:ciphertext", "private-key")
	result := credential(row)
	if result.Password == nil || *result.Password != secretMask {
		t.Fatal("password was not masked")
	}
	if result.PrivateKey == nil || *result.PrivateKey != secretMask {
		t.Fatal("private key was not masked")
	}
}

func dbCredential(password, privateKey string) db.AssetsCredential {
	return db.AssetsCredential{Password: sql.NullString{String: password, Valid: true}, PrivateKey: sql.NullString{String: privateKey, Valid: true}}
}

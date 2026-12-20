package auth

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-hub/backend/crypto"
	"github.com/bejix/upstream-hub/backend/storage"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

const (
	testUser     = "hub-admin"
	testPassword = "local-test-password"
	testIP       = "192.0.2.1"
)

type securityFixture struct {
	*Service
	now  time.Time
	path string
}

func newSecurityFixture(t *testing.T) *securityFixture {
	t.Helper()
	f := &securityFixture{
		path: filepath.Join(t.TempDir(), "security.db"),
		now:  time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
	}
	f.reopen(t)
	return f
}

func (f *securityFixture) reopen(t *testing.T) {
	t.Helper()
	if f.Service != nil {
		old, err := f.security.db.DB()
		if err != nil || old.Close() != nil {
			t.Fatal("close previous test database")
		}
	}
	db, err := storage.Open(storage.DBConfig{Driver: storage.DBDriverSQLite, Path: f.path})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher("local-test-app-secret")
	if err != nil {
		t.Fatal(err)
	}
	sec, err := NewSecurity(db, cipher)
	if err != nil {
		t.Fatal(err)
	}
	sec.now = func() time.Time { return f.now }
	f.Service, err = New(testUser, testPassword, "local-test-token-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := sec.Bind(f.Service); err != nil {
		t.Fatal(err)
	}
}

func (f *securityFixture) state(t *testing.T) storage.AdminSecurity {
	t.Helper()
	var state storage.AdminSecurity
	if err := f.security.db.First(&state, 1).Error; err != nil {
		t.Fatal(err)
	}
	return state
}

func testTOTP(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := totp.GenerateCode(secret, at)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (f *securityFixture) enable(t *testing.T) (string, *Setup, *Session) {
	t.Helper()
	old, _, err := f.Login(testUser, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	setup, err := f.StartSetup(testPassword, testIP, old)
	if err != nil {
		t.Fatal(err)
	}
	session, err := f.ChangeFactor(true, testPassword, testTOTP(t, setup.Secret, f.now), testIP, old)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.RecoveryCodes) != 8 {
		t.Fatal("expected eight recovery codes on enrollment")
	}
	return old, setup, session
}

func (f *securityFixture) expectLogin(t *testing.T, password, code, ip string, want error) {
	t.Helper()
	token, expiry, err := f.LoginWithCode(testUser, password, code, ip)
	if err != want {
		t.Fatalf("login returned %v, want %v", err, want)
	}
	if err != nil {
		if token != "" || !expiry.IsZero() {
			t.Fatal("failed login issued a session")
		}
	} else if user, err := f.Verify(token); err != nil || user != testUser {
		t.Fatal("successful login did not issue a valid session")
	}
}

func TestSecuritySetupNeedsPasswordSessionAndFreshConfirmation(t *testing.T) {
	f := newSecurityFixture(t)
	token, _, err := f.Login(testUser, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if setup, err := f.StartSetup("wrong", testIP, token); err != ErrCredentials || setup != nil {
		t.Fatal("setup allowed without a valid password")
	}
	setup, err := f.StartSetup(testPassword, testIP, token)
	if err != nil {
		t.Fatal(err)
	}
	key, err := otp.NewKeyFromURL(setup.URI)
	if err != nil || key.Type() != "totp" || key.Secret() != setup.Secret ||
		key.AccountName() != testUser || key.Issuer() != "Upstream Hub" {
		t.Fatal("invalid authenticator enrollment URI")
	}
	if p := f.security.pending; p == nil || p.encrypted == "" || p.encrypted == setup.Secret {
		t.Fatal("pending enrollment must be encrypted")
	}
	code := testTOTP(t, setup.Secret, f.now)
	if _, err := f.ChangeFactor(true, testPassword, code, testIP, "other-session"); err != ErrSetupExpired {
		t.Fatal("setup was not bound to the original session")
	}
	if _, err := f.ChangeFactor(true, testPassword, "invalid", testIP, token); err != ErrInvalidCode {
		t.Fatal("invalid confirmation accepted")
	}
	f.now = f.now.Add(10 * time.Minute)
	if _, err := f.ChangeFactor(true, testPassword, testTOTP(t, setup.Secret, f.now), testIP, token); err != ErrSetupExpired {
		t.Fatal("expired enrollment accepted")
	}
	if f.state(t) != (storage.AdminSecurity{ID: 1}) {
		t.Fatal("unconfirmed enrollment changed persistent security state")
	}
	f.expectLogin(t, testPassword, "", testIP, nil)
}

func TestSecurityEnrollmentRestartAndSessionRevocation(t *testing.T) {
	f := newSecurityFixture(t)
	old, setup, session := f.enable(t)
	state := f.state(t)
	plain, err := f.security.cipher.Decrypt(state.Secret)
	if err != nil || plain != setup.Secret || state.Secret == setup.Secret || state.LastStep != f.now.Unix()/30 {
		t.Fatal("enrollment did not persist the encrypted secret and consumed step")
	}
	hashes := strings.Fields(state.RecoveryHashes)
	if len(hashes) != len(session.RecoveryCodes) {
		t.Fatal("missing recovery hashes")
	}
	for i, code := range session.RecoveryCodes {
		raw := strings.ReplaceAll(code, "-", "")
		if hashes[i] != recoveryHash(raw) || strings.Contains(state.RecoveryHashes, raw) {
			t.Fatal("recovery codes must only be stored as hashes")
		}
	}
	f.reopen(t)
	if _, err := f.Verify(old); err == nil {
		t.Fatal("session issued before enrollment survived restart")
	}
	if _, err := f.Verify(session.Token); err != nil {
		t.Fatal("session issued on enrollment did not survive restart")
	}
	if f.security.Bind(nil) != ErrAuthRequired || f.security.CheckLoginEnabled(false) != ErrAuthRequired {
		t.Fatal("cannot switch to anonymous access while a factor is enabled")
	}
	f.expectLogin(t, testPassword, "", testIP, ErrSecondFactor)
	if _, err := f.StartSetup(testPassword, testIP, session.Token); err != ErrStateChanged {
		t.Fatal("active factor could be overwritten")
	}
	if _, err := f.ChangeFactor(false, "wrong", session.RecoveryCodes[0], testIP, session.Token); err != ErrCredentials {
		t.Fatal("disabling a factor must require the password")
	}
	if _, err := f.ChangeFactor(false, testPassword, "", testIP, session.Token); err != ErrInvalidCode {
		t.Fatal("disabling a factor must require a code")
	}
	if f.state(t) != state {
		t.Fatal("rejected requests modified security state")
	}
	disabled, err := f.ChangeFactor(false, testPassword, session.RecoveryCodes[0], testIP, session.Token)
	if err != nil || len(disabled.RecoveryCodes) != 0 {
		t.Fatal("failed to disable the factor with a valid recovery code")
	}
	f.reopen(t)
	if f.state(t) != (storage.AdminSecurity{ID: 1, Revision: state.Revision + 1}) || f.security.Bind(nil) != nil {
		t.Fatal("disabling must clear the factor and allow anonymous configuration again")
	}
	for _, token := range []string{old, session.Token} {
		if _, err := f.Verify(token); err == nil {
			t.Fatal("a prior session became valid again after disabling the factor")
		}
	}
	if _, err := f.Verify(disabled.Token); err != nil {
		t.Fatal("new session was invalid after disabling the factor")
	}
}

func TestSecurityTOTPExpirySkewAndReplay(t *testing.T) {
	f := newSecurityFixture(t)
	// Use a fixed fixture so adjacent time steps cannot randomly share digits.
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	encrypted, err := f.security.cipher.Encrypt(secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.security.db.Save(&storage.AdminSecurity{ID: 1, Secret: encrypted, Revision: 1}).Error; err != nil {
		t.Fatal(err)
	}
	base := f.now
	check := func(offset time.Duration, want error) {
		t.Helper()
		f.expectLogin(t, testPassword, testTOTP(t, secret, base.Add(offset)), testIP, want)
	}
	check(-time.Minute, ErrInvalidCode)
	check(time.Minute, ErrInvalidCode)
	check(-30*time.Second, nil)
	check(-30*time.Second, ErrInvalidCode)
	check(30*time.Second, nil)
	f.reopen(t)
	check(0, ErrInvalidCode)
	f.now = base.Add(30 * time.Second)
	check(30*time.Second, ErrInvalidCode)
	f.now = base.Add(time.Minute)
	check(time.Minute, nil)
}

func TestSecurityConcurrentRecoveryCodeIsSingleUse(t *testing.T) {
	f := newSecurityFixture(t)
	_, setup, session := f.enable(t)
	code := session.RecoveryCodes[0]
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, _, err := f.LoginWithCode(testUser, testPassword, strings.ToLower(code), testIP)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if !((first == nil && second == ErrInvalidCode) || (second == nil && first == ErrInvalidCode)) {
		t.Fatalf("expected one successful recovery, got %v and %v", first, second)
	}
	f.reopen(t)
	f.expectLogin(t, testPassword, code, testIP, ErrInvalidCode)
	status, err := f.SecurityStatus()
	if err != nil || !status.Enabled || status.Remaining != 7 {
		t.Fatal("recovery must consume exactly one code and leave the factor enabled")
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{testPassword, code, strings.ToLower(code), setup.Secret, session.Token, f.state(t).Secret} {
		if strings.Contains(string(raw), sensitive) {
			t.Fatal("status or login history exposed sensitive data")
		}
	}
	f.expectLogin(t, testPassword, session.RecoveryCodes[1], testIP, nil)
}

func TestSecurityLoginThrottling(t *testing.T) {
	f := newSecurityFixture(t)
	const otherIP = "192.0.2.2"
	for range 5 {
		f.expectLogin(t, "wrong", "", testIP, ErrCredentials)
	}
	f.expectLogin(t, testPassword, "", testIP, ErrThrottled)
	f.expectLogin(t, testPassword, "", otherIP, nil)
	f.now = f.now.Add(10 * time.Minute)
	f.expectLogin(t, testPassword, "", testIP, nil)
	_, _, session := f.enable(t)
	for range 5 {
		f.expectLogin(t, testPassword, "invalid", testIP, ErrInvalidCode)
	}
	f.now = f.now.Add(10*time.Minute - time.Second)
	f.expectLogin(t, testPassword, session.RecoveryCodes[0], otherIP, ErrThrottled)
	f.now = f.now.Add(time.Second)
	f.expectLogin(t, testPassword, session.RecoveryCodes[0], otherIP, nil)
}

func TestLegacyTokenWithNoRevision(t *testing.T) {
	f := newSecurityFixture(t)
	token, err := f.sign(claims{Sub: testUser, Exp: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Verify(token); err != nil {
		t.Fatal("legacy session was rejected before enrollment")
	}
	f.enable(t)
	if _, err := f.Verify(token); err == nil {
		t.Fatal("legacy session remained valid after enrollment")
	}
}

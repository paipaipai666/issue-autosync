package panel

import (
	"testing"
	"time"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	stored := HashPassword("correct horse", 4096)
	if !VerifyPassword(stored, "correct horse") {
		t.Fatal("VerifyPassword rejected the right password")
	}
	if VerifyPassword(stored, "wrong horse") {
		t.Fatal("VerifyPassword accepted the wrong password")
	}
	if VerifyPassword("", "correct horse") {
		t.Fatal("VerifyPassword accepted an empty stored hash")
	}
	if VerifyPassword("not-a-hash", "correct horse") {
		t.Fatal("VerifyPassword accepted a malformed stored hash")
	}
}

func TestPasswordHashIsSalted(t *testing.T) {
	first := HashPassword("same", 4096)
	second := HashPassword("same", 4096)
	if first == second {
		t.Fatal("two hashes of the same password are identical; the salt is not used")
	}
}

func TestSessionRoundTrip(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	auth, err := NewAuth(AuthOptions{
		User: "ops", PasswordHash: HashPassword("pw", 4096), Secret: "secret",
		TTL: time.Hour, LoginLimit: 5, LoginWindow: 5 * time.Minute,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewAuth: %v", err)
	}
	token := auth.Sign("ops")
	if !auth.VerifyToken(token) {
		t.Fatal("VerifyToken rejected a freshly signed token")
	}
	if auth.VerifyToken(token + "x") {
		t.Fatal("VerifyToken accepted a tampered token")
	}

	now = now.Add(2 * time.Hour)
	if auth.VerifyToken(token) {
		t.Fatal("VerifyToken accepted an expired token")
	}
}

func TestSessionSecretMatters(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	options := AuthOptions{
		User: "ops", PasswordHash: HashPassword("pw", 4096), Secret: "secret",
		TTL: time.Hour, LoginLimit: 5, LoginWindow: 5 * time.Minute,
		Now: func() time.Time { return now },
	}
	auth, err := NewAuth(options)
	if err != nil {
		t.Fatalf("NewAuth: %v", err)
	}
	token := auth.Sign("ops")

	options.Secret = "another-secret"
	other, err := NewAuth(options)
	if err != nil {
		t.Fatalf("NewAuth: %v", err)
	}
	if other.VerifyToken(token) {
		t.Fatal("a token signed with one secret verified under another")
	}
}

func TestLoginRateLimitBlocksTheWindow(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	auth, err := NewAuth(AuthOptions{
		User: "ops", PasswordHash: HashPassword("pw", 4096), Secret: "secret",
		TTL: time.Hour, LoginLimit: 3, LoginWindow: 5 * time.Minute,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewAuth: %v", err)
	}
	for range 3 {
		if ok, _ := auth.Login("1.2.3.4", "ops", "wrong"); ok {
			t.Fatal("a wrong password was accepted")
		}
	}
	if ok, wait := auth.Login("1.2.3.4", "ops", "pw"); ok || wait <= 0 {
		t.Fatalf("Login after the limit = %v, wait = %v; want a refusal with a wait", ok, wait)
	}
	if ok, _ := auth.Login("5.6.7.8", "ops", "pw"); !ok {
		t.Fatal("a different address was blocked by another address's failures")
	}

	now = now.Add(6 * time.Minute)
	if ok, _ := auth.Login("1.2.3.4", "ops", "pw"); !ok {
		t.Fatal("Login stayed blocked after the window passed")
	}
}

func TestLoginRejectsAnotherUser(t *testing.T) {
	auth, err := NewAuth(AuthOptions{
		User: "ops", PasswordHash: HashPassword("pw", 4096), Secret: "secret",
		TTL: time.Hour, LoginLimit: 5, LoginWindow: time.Minute,
	})
	if err != nil {
		t.Fatalf("NewAuth: %v", err)
	}
	if ok, _ := auth.Login("1.2.3.4", "admin", "pw"); ok {
		t.Fatal("Login accepted a different user name")
	}
}

func TestNewAuthRejectsIncompleteOptions(t *testing.T) {
	for _, options := range []AuthOptions{
		{PasswordHash: "x", Secret: "s", TTL: time.Hour},
		{User: "u", Secret: "s", TTL: time.Hour},
		{User: "u", PasswordHash: "x", TTL: time.Hour},
		{User: "u", PasswordHash: "x", Secret: "s"},
	} {
		if _, err := NewAuth(options); err == nil {
			t.Fatalf("NewAuth accepted incomplete options: %+v", options)
		}
	}
}

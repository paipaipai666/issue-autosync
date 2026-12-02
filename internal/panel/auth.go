package panel

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	passwordScheme       = "pbkdf2-sha256"
	passwordSaltBytes    = 16
	passwordKeyBytes     = 32
	defaultIterations    = 600000
	defaultLoginLimit    = 5
	defaultLoginWindow   = 5 * time.Minute
	cookieName           = "issue_autosync_panel"
	cookieSessionSeconds = int64(60 * 60 * 12)
)

// HashPassword derives a storable hash. The format is scheme$iterations$salt$key.
func HashPassword(password string, iterations int) string {
	if iterations <= 0 {
		iterations = defaultIterations
	}
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, passwordKeyBytes)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%s$%d$%s$%s", passwordScheme, iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key))
}

// VerifyPassword reports whether password matches a stored hash.
func VerifyPassword(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != passwordScheme {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations <= 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// AuthOptions configures the single panel account and its session behaviour.
type AuthOptions struct {
	User         string
	PasswordHash string
	Secret       string
	TTL          time.Duration
	LoginLimit   int
	LoginWindow  time.Duration
	Now          func() time.Time
}

// Auth verifies the panel account and signs session cookies.
type Auth struct {
	user        string
	hash        string
	secret      []byte
	ttl         time.Duration
	loginLimit  int
	loginWindow time.Duration
	now         func() time.Time

	mu       sync.Mutex
	failures map[string]failureWindow
}

type failureWindow struct {
	count int
	start time.Time
}

// NewAuth validates its options; a panel account without credentials is a
// configuration error, not a default.
func NewAuth(options AuthOptions) (*Auth, error) {
	if strings.TrimSpace(options.User) == "" {
		return nil, errors.New("panel user is empty")
	}
	if strings.TrimSpace(options.PasswordHash) == "" {
		return nil, errors.New("panel password hash is empty")
	}
	if strings.TrimSpace(options.Secret) == "" {
		return nil, errors.New("panel session secret is empty")
	}
	if options.TTL <= 0 {
		return nil, errors.New("panel session ttl must be positive")
	}
	limit := options.LoginLimit
	if limit <= 0 {
		limit = defaultLoginLimit
	}
	window := options.LoginWindow
	if window <= 0 {
		window = defaultLoginWindow
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &Auth{
		user: options.User, hash: options.PasswordHash, secret: []byte(options.Secret),
		ttl: options.TTL, loginLimit: limit, loginWindow: window, now: now,
		failures: map[string]failureWindow{},
	}, nil
}

// Sign returns a session token for user that expires after the configured TTL.
func (a *Auth) Sign(user string) string {
	expiry := a.now().Add(a.ttl).Unix()
	payload := user + "|" + strconv.FormatInt(expiry, 10)
	mac := a.mac(payload)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + hex.EncodeToString(mac)
}

// VerifyToken checks the signature, the expiry, and the account name.
func (a *Auth) VerifyToken(token string) bool {
	encoded, signature, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	signatureBytes, err := hex.DecodeString(signature)
	if err != nil || !hmac.Equal(signatureBytes, a.mac(string(payloadBytes))) {
		return false
	}
	user, expiryText, ok := strings.Cut(string(payloadBytes), "|")
	if !ok || user != a.user {
		return false
	}
	expiry, err := strconv.ParseInt(expiryText, 10, 64)
	if err != nil {
		return false
	}
	return a.now().Unix() < expiry
}

// Login checks the rate limit, then the credentials. A refusal caused by the
// limit returns the remaining wait; other refusals return zero.
func (a *Auth) Login(ip, user, password string) (bool, time.Duration) {
	if wait, blocked := a.blockedFor(ip); blocked {
		return false, wait
	}
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(a.user)) == 1
	passOK := VerifyPassword(a.hash, password)
	if !userOK || !passOK {
		a.recordFailure(ip)
		return false, 0
	}
	a.clearFailures(ip)
	return true, 0
}

func (a *Auth) blockedFor(ip string) (time.Duration, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	window, ok := a.failures[ip]
	if !ok {
		return 0, false
	}
	elapsed := a.now().Sub(window.start)
	if elapsed >= a.loginWindow {
		delete(a.failures, ip)
		return 0, false
	}
	if window.count < a.loginLimit {
		return 0, false
	}
	return a.loginWindow - elapsed, true
}

func (a *Auth) recordFailure(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	window, ok := a.failures[ip]
	if !ok || a.now().Sub(window.start) >= a.loginWindow {
		a.failures[ip] = failureWindow{count: 1, start: a.now()}
		return
	}
	window.count++
	a.failures[ip] = window
}

func (a *Auth) clearFailures(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.failures, ip)
}

func (a *Auth) mac(payload string) []byte {
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (a *Auth) expiry() time.Time {
	return a.now().Add(a.ttl)
}

// Authenticated reports whether the request carries a valid session cookie.
func (a *Auth) Authenticated(r *http.Request) bool {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	return a.VerifyToken(cookie.Value)
}

// SetSession writes the signed session cookie.
func (a *Auth) SetSession(w http.ResponseWriter, user string) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: a.Sign(user), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Expires: a.expiry(), MaxAge: int(a.ttl.Seconds()),
	})
}

// ClearSession expires the session cookie.
func (a *Auth) ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Expires: time.Unix(0, 0), MaxAge: -1,
	})
}

// SessionTTL reports the configured session lifetime for the login page.
func (a *Auth) SessionTTL() time.Duration {
	return a.ttl
}

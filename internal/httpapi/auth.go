package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"subhub/internal/store"
)

const (
	cookieName  = "subhub_session"
	sessionLife = 30 * 24 * time.Hour

	maxFailures = 5
	lockTime    = 15 * time.Minute
	minPassword = 10

	accountKey = "account"
)

// account stores its argon2id parameters so they can be raised later.
type account struct {
	User    string `json:"user"`
	Salt    []byte `json:"salt"`
	Hash    []byte `json:"hash"`
	Time    uint32 `json:"time"`
	Memory  uint32 `json:"memory"` // KiB
	Threads uint8  `json:"threads"`
}

func (a account) matches(user, password string) bool {
	hash := argon2.IDKey([]byte(password), a.Salt, a.Time, a.Memory, a.Threads, uint32(len(a.Hash)))
	okHash := subtle.ConstantTimeCompare(hash, a.Hash)
	okUser := subtle.ConstantTimeCompare([]byte(user), []byte(a.User))
	return okHash&okUser == 1
}

// SetPassword creates or replaces the only account and ends all sessions.
func SetPassword(st *store.Store, user, password string) error {
	user = strings.TrimSpace(user)
	if user == "" {
		return errors.New("用户名不能为空")
	}
	if utf8.RuneCountInString(password) < minPassword {
		return errors.New("密码至少需要 10 个字符")
	}
	a := account{User: user, Salt: make([]byte, 16), Time: 2, Memory: 19 * 1024, Threads: 1}
	_, _ = rand.Read(a.Salt) // never fails
	a.Hash = argon2.IDKey([]byte(password), a.Salt, a.Time, a.Memory, a.Threads, 32)
	if err := st.SetSetting(accountKey, a); err != nil {
		return err
	}
	return st.DeleteOtherSessions("")
}

func (s *server) account() (account, bool, error) {
	var a account
	ok, err := s.Store.Setting(accountKey, &a)
	return a, ok, err
}

// limiter counts failed logins per address. It lives in memory: restarting the
// service clears it, which an attacker cannot trigger.
type limiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
}

// limitKey treats an IPv6 /64 as one client, since a single host owns all of it.
func limitKey(ip string) string {
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		if p, err := a.WithZone("").Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip
}

// attempt reserves a try, so that parallel guesses cannot exceed the limit.
func (l *limiter) attempt(ip string, now time.Time) bool {
	ip = limitKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		l.failures = map[string][]time.Time{}
	}
	if len(l.failures) > 10000 {
		for k, times := range l.failures {
			if now.Sub(times[len(times)-1]) > lockTime {
				delete(l.failures, k)
			}
		}
	}
	var recent []time.Time
	for _, t := range l.failures[ip] {
		if now.Sub(t) <= lockTime {
			recent = append(recent, t)
		}
	}
	if len(recent) >= maxFailures {
		l.failures[ip] = recent
		return false
	}
	l.failures[ip] = append(recent, now)
	return true
}

func (l *limiter) reset(ip string) {
	ip = limitKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, ip)
}

// MustPrefixes parses CIDR ranges that are known to be valid.
func MustPrefixes(list ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func (s *server) trusted(addr string) bool {
	ip, err := netip.ParseAddr(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	for _, p := range s.TrustedProxies {
		if p.Contains(ip.Unmap()) {
			return true
		}
	}
	return false
}

func peer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// clientIP walks X-Forwarded-For from the right and stops at the first address
// that is not a trusted proxy. Anything further left can be forged.
func (s *server) clientIP(r *http.Request) string {
	ip := peer(r)
	if !s.trusted(ip) {
		return ip
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		if _, err := netip.ParseAddr(hop); err != nil {
			break
		}
		ip = hop
		if !s.trusted(hop) {
			break
		}
	}
	return ip
}

func (s *server) https(r *http.Request) bool {
	return r.TLS != nil || s.trusted(peer(r)) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// sameOrigin requires browsers to state that a write comes from this site. Only
// the host is compared, since a proxy may hide whether the page used HTTPS.
func sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func (s *server) session(r *http.Request) (hash string, ok bool, err error) {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return "", false, nil
	}
	hash = hashToken(c.Value)
	ok, err = s.Store.SessionValid(hash, s.Now())
	return hash, ok, err
}

func (s *server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, ok, err := s.session(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !ok {
			reply(w, http.StatusUnauthorized, errorBody{"请先登录"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			reply(w, http.StatusForbidden, errorBody{"请求来源不正确。如果使用反向代理，请保留原始的 Host 请求头"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: s.https(r),
	})
}

func (s *server) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Username, Password string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	a, ok, err := s.account()
	if err != nil {
		return err
	}
	if !ok {
		return httpError{http.StatusForbidden, "还没有设置管理账号，请先在服务器上运行 subhub set-password"}
	}
	ip := s.clientIP(r)
	if !s.limit.attempt(ip, s.Now()) {
		return httpError{http.StatusTooManyRequests, "输错次数过多，请 15 分钟后再试"}
	}
	s.hashing <- struct{}{} // each check needs 19 MiB; bound the total
	valid := a.matches(strings.TrimSpace(in.Username), in.Password)
	<-s.hashing
	if !valid {
		s.Log.Warn("login failed", "ip", ip)
		return httpError{http.StatusUnauthorized, "用户名或密码不正确"}
	}
	s.limit.reset(ip)
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails
	token := base64.RawURLEncoding.EncodeToString(raw)
	if err := s.Store.AddSession(hashToken(token), s.Now().Add(sessionLife)); err != nil {
		return err
	}
	s.setCookie(w, r, token, int(sessionLife/time.Second))
	reply(w, http.StatusOK, map[string]string{"user": a.User})
	return nil
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) error {
	hash, _, err := s.session(r)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteSession(hash); err != nil {
		return err
	}
	s.setCookie(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// me tells the page what to show before and after signing in.
func (s *server) me(w http.ResponseWriter, r *http.Request) error {
	a, configured, err := s.account()
	if err != nil {
		return err
	}
	_, ok, err := s.session(r)
	if err != nil {
		return err
	}
	out := map[string]any{"configured": configured, "user": "", "insecure": s.insecure(r)}
	if ok {
		out["user"] = a.User
	}
	reply(w, http.StatusOK, out)
	return nil
}

// insecure reports plain HTTP from outside the local network.
func (s *server) insecure(r *http.Request) bool {
	if s.https(r) {
		return false
	}
	ip, err := netip.ParseAddr(s.clientIP(r))
	if err != nil {
		return true
	}
	ip = ip.Unmap()
	return !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

func (s *server) changePassword(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Current, Next string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	a, _, err := s.account()
	if err != nil {
		return err
	}
	ip := s.clientIP(r)
	if !s.limit.attempt(ip, s.Now()) {
		return httpError{http.StatusTooManyRequests, "输错次数过多，请 15 分钟后再试"}
	}
	s.hashing <- struct{}{}
	valid := a.matches(a.User, in.Current)
	<-s.hashing
	if !valid {
		return httpError{http.StatusForbidden, "当前密码不正确"}
	}
	s.limit.reset(ip)
	hash, _, err := s.session(r)
	if err != nil {
		return err
	}
	if err := SetPassword(s.Store, a.User, in.Next); err != nil {
		return err
	}
	// SetPassword ended every session; keep the one that made the change.
	if err := s.Store.AddSession(hash, s.Now().Add(sessionLife)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/argon2"

	"relay/internal/domain/identity"
	"relay/internal/fault"
)

type Store interface {
	Allow(context.Context, []byte, int) error
	CreateCustomer(context.Context, identity.Credential, []byte) (string, error)
	Find(context.Context, string, string) (identity.Credential, error)
	Issue(context.Context, identity.Credential, []byte) error
	Rotate(context.Context, identity.Credential, bool) error
	Session(context.Context, []byte, string) (identity.Principal, error)
	Bearer(context.Context, []byte, string) (identity.Principal, error)
	Logout(context.Context, []byte) error
	Rename(context.Context, string, string) error
	User(context.Context, string, string) (identity.User, error)
	Users(context.Context, string, int) ([]identity.User, int, error)
	Update(context.Context, string, string, identity.Policy) error
	Adjust(context.Context, string, string, identity.Adjustment) error
	Entries(context.Context, string) ([]identity.Entry, error)
	Keys(context.Context, string) ([]identity.Key, error)
	Save(context.Context, identity.Principal, string, identity.KeySpec, string, []byte) (identity.Key, error)
	Revoke(context.Context, identity.Principal, string, string) error
}
type Service struct{ store Store }

func New(store Store) *Service { return &Service{store: store} }

func Digest(token string) []byte { v := sha256.Sum256([]byte(token)); return v[:] }
func Token(prefix string) string {
	var data [32]byte
	rand.Read(data[:])
	return prefix + base64.RawURLEncoding.EncodeToString(data[:])
}
func invalid(msg string) error { return fault.New(400, "invalid_input", msg) }
func denied() error            { return fault.New(401, "unauthorized", "登录已失效，请重新登录") }
func badLogin() error {
	return fault.New(401, "invalid_credentials", "邮箱、密码错误或账号已停用")
}
func validText(v string, n int) bool {
	return v != "" && utf8.RuneCountInString(v) <= n && strings.IndexFunc(v, unicode.IsControl) < 0
}
func normalize(address string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(address))
	a, e := mail.ParseAddress(v)
	_, domain, found := strings.Cut(v, "@")
	if e != nil || !found || len(v) > 254 || a.Address != v || !strings.Contains(domain, ".") {
		return "", invalid("请填写有效的邮箱地址")
	}
	return v, nil
}
func passwordOK(v string) bool {
	n := utf8.RuneCountInString(v)
	return n >= 10 && n <= 128 && strings.TrimSpace(v) != ""
}

var slots = make(chan struct{}, 4)

func derive(ctx context.Context, pw string, salt []byte) ([]byte, error) {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		return nil, fault.New(429, "busy", "登录请求较多，请稍后再试")
	}
	return argon2.IDKey([]byte(pw), salt, 2, 19*1024, 1, 32), nil
}

type Result struct {
	User     identity.User `json:"user"`
	Recovery string        `json:"recovery_code,omitempty"`
	Session  string        `json:"-"`
}

// NewCredential shares validation and password encoding with the offline SQL
// helper. It cannot choose a role, create a database record or start a session.
func NewCredential(ctx context.Context, name, address, password string) (identity.Credential, string, error) {
	var c identity.Credential
	email, e := normalize(address)
	if e != nil {
		return c, "", e
	}
	name = strings.TrimSpace(name)
	if !validText(name, 60) {
		return c, "", invalid("名称应为 1～60 个字符")
	}
	if !passwordOK(password) {
		return c, "", invalid("密码应为 10～128 个字符")
	}
	c.Name, c.Email, c.Salt = name, email, make([]byte, 16)
	rand.Read(c.Salt)
	if c.Hash, e = derive(ctx, password, c.Salt); e != nil {
		return c, "", e
	}
	recovery := Token("recovery_")
	c.Recovery = Digest(recovery)
	return c, recovery, nil
}

func (s *Service) RegisterCustomer(ctx context.Context, name, address, password string) (Result, error) {
	c, recovery, e := NewCredential(ctx, name, address, password)
	if e != nil {
		return Result{}, e
	}
	r := Result{Recovery: recovery, Session: Token("rs_")}
	id, e := s.store.CreateCustomer(ctx, c, Digest(r.Session))
	if e != nil {
		return Result{}, e
	}
	r.User, e = s.store.User(ctx, identity.Customer, id)
	return r, e
}
func (s *Service) Allow(ctx context.Context, bucket string, max int) error {
	return s.store.Allow(ctx, Digest(bucket), max)
}
func (s *Service) Login(ctx context.Context, role, address, pw string) (Result, error) {
	var r Result
	email, e := normalize(address)
	if e != nil || len(pw) > 512 {
		return r, badLogin()
	}
	if e = s.Allow(ctx, "login/"+role+"/"+email, 12); e != nil {
		return r, e
	}
	c, e := s.store.Find(ctx, role, email)
	if e != nil {
		return r, e
	}
	if c.ID == "" {
		c.Salt = make([]byte, 16)
	}
	hash, e := derive(ctx, pw, c.Salt)
	if e != nil {
		return r, e
	}
	if subtle.ConstantTimeCompare(hash, c.Hash) != 1 || !c.Enabled {
		return r, badLogin()
	}
	r.Session = Token("rs_")
	if e = s.store.Issue(ctx, c, Digest(r.Session)); e != nil {
		return Result{}, e
	}
	r.User, e = s.store.User(ctx, role, c.ID)
	return r, e
}
func (s *Service) Password(ctx context.Context, p identity.Principal, email, proof, pw string) (string, error) {
	if !passwordOK(pw) {
		return "", invalid("新密码应为 10～128 个字符")
	}
	reset := p.UserID == ""
	if !reset {
		u, e := s.Me(ctx, p)
		if e != nil {
			return "", e
		}
		email = u.Email
	}
	address, e := normalize(email)
	if e != nil {
		return "", e
	}
	if e = s.Allow(ctx, "password/"+p.Role+"/"+address, 10); e != nil {
		return "", e
	}
	c, e := s.store.Find(ctx, p.Role, address)
	if e != nil {
		return "", e
	}
	if reset {
		if subtle.ConstantTimeCompare(Digest(strings.TrimSpace(proof)), c.Recovery) != 1 || !c.Enabled {
			return "", fault.New(400, "invalid_recovery", "邮箱或恢复码无效，或账号已停用")
		}
	} else {
		if p.UserID != c.ID || !c.Enabled || len(proof) > 512 {
			return "", denied()
		}
		hash, e := derive(ctx, proof, c.Salt)
		if e != nil {
			return "", e
		}
		if subtle.ConstantTimeCompare(hash, c.Hash) != 1 {
			return "", invalid("原密码不正确")
		}
	}
	rand.Read(c.Salt)
	if c.Hash, e = derive(ctx, pw, c.Salt); e != nil {
		return "", e
	}
	code := Token("recovery_")
	c.Recovery = Digest(code)
	if e = s.store.Rotate(ctx, c, reset); e != nil {
		return "", e
	}
	return code, nil
}
func (s *Service) Authenticate(ctx context.Context, role, session, bearer, scope string) (identity.Principal, error) {
	if bearer != "" {
		if role != identity.Customer || scope == "" || !strings.HasPrefix(bearer, "Bearer rk_") || len(bearer) != 53 {
			return identity.Principal{}, denied()
		}
		return s.store.Bearer(ctx, Digest(strings.TrimPrefix(bearer, "Bearer ")), scope)
	}
	if !strings.HasPrefix(session, "rs_") || len(session) != 46 {
		return identity.Principal{}, denied()
	}
	return s.store.Session(ctx, Digest(session), role)
}
func (s *Service) Logout(ctx context.Context, p identity.Principal) error {
	return s.store.Logout(ctx, p.Session)
}
func (s *Service) Me(ctx context.Context, p identity.Principal) (identity.User, error) {
	if p.KeyID != "" || p.UserID == "" {
		return identity.User{}, denied()
	}
	return s.store.User(ctx, p.Role, p.UserID)
}
func (s *Service) Rename(ctx context.Context, p identity.Principal, name string) (identity.User, error) {
	name = strings.TrimSpace(name)
	if !validText(name, 60) {
		return identity.User{}, invalid("名称应为 1～60 个字符")
	}
	if e := s.store.Rename(ctx, p.UserID, name); e != nil {
		return identity.User{}, e
	}
	return s.Me(ctx, p)
}

func validID(id string) bool { return len(id) == 36 && uuid.Validate(id) == nil }
func customer(p identity.Principal) bool {
	return p.Role == identity.Customer && p.TenantID != "" && p.KeyID == ""
}
func (s *Service) Keys(ctx context.Context, p identity.Principal) ([]identity.Key, error) {
	if !customer(p) {
		return nil, denied()
	}
	return s.store.Keys(ctx, p.TenantID)
}
func (s *Service) Save(ctx context.Context, p identity.Principal, id string, k identity.KeySpec) (identity.Key, string, error) {
	var key identity.Key
	if !customer(p) {
		return key, "", denied()
	}
	k.Name = strings.TrimSpace(k.Name)
	if !validText(k.Name, 60) || len(k.Scopes) == 0 || k.Daily < 0 || k.Daily > 10000000 || k.Limit < 0 || k.Limit > 1000000000000 {
		return key, "", invalid("请检查密钥名称、权限和限额")
	}
	valid := map[string]bool{"catalog": true, "billing": true, "files": true, "tasks": true}
	for _, v := range k.Scopes {
		if !valid[v] {
			return key, "", invalid("权限无效或重复")
		}
		delete(valid, v)
	}
	if k.Expires != nil && !k.Expires.After(time.Now()) && (id == "" || k.Enabled) {
		return key, "", invalid("到期时间需晚于当前时间")
	}
	var secret, prefix string
	var digest []byte
	if id == "" {
		k.Enabled = true
		secret = Token("rk_")
		prefix = secret[:12]
		digest = Digest(secret)
	} else if !validID(id) {
		return key, "", invalid("密钥编号无效")
	}
	key, e := s.store.Save(ctx, p, id, k, prefix, digest)
	if e != nil {
		return identity.Key{}, "", e
	}
	return key, secret, nil
}
func (s *Service) Revoke(ctx context.Context, p identity.Principal, user, id string) error {
	if customer(p) {
		user = p.UserID
	} else if p.Role != identity.Admin || p.KeyID != "" {
		return denied()
	}
	if !validID(user) || !validID(id) {
		return invalid("用户或密钥编号无效")
	}
	return s.store.Revoke(ctx, p, user, id)
}

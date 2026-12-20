package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-hub/backend/crypto"
	"github.com/bejix/upstream-hub/backend/storage"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCredentials   = errors.New("用户名或密码错误")
	ErrSecondFactor  = errors.New("需要双重认证")
	ErrInvalidCode   = errors.New("验证码错误、已使用或已过期，请使用新验证码")
	ErrSetupExpired  = errors.New("绑定已失效，请重新生成二维码")
	ErrStateChanged  = errors.New("双重认证状态已改变，请刷新后重试")
	ErrThrottled     = errors.New("验证失败次数过多，请稍后再试，最多等待 10 分钟")
	ErrAuthRequired  = errors.New("请先关闭双重认证，再停用后台登录")
	ErrLoginNotSaved = errors.New("请先保存启用登录鉴权的配置，再绑定验证器")
	ErrUnavailable   = errors.New("登录安全服务暂不可用")
)

type Security struct {
	db       *gorm.DB
	cipher   *crypto.Cipher
	now      func() time.Time
	mu       sync.Mutex
	failures map[string]failureWindow
	sweepAt  time.Time
	pending  *enrollment
}

type failureWindow struct {
	until time.Time
	count int
}

type enrollment struct {
	session   [32]byte
	encrypted string
	until     time.Time
}

type SecurityStatus struct {
	Enabled   bool                      `json:"enabled"`
	Remaining int                       `json:"remaining"`
	Events    []storage.AdminLoginEvent `json:"events"`
}

type Setup struct {
	URI    string `json:"uri"`
	Secret string `json:"secret"`
}

type Session struct {
	Token         string   `json:"token"`
	ExpiresAt     int64    `json:"expires_at"`
	RecoveryCodes []string `json:"recovery_codes,omitempty"`
}

func NewSecurity(db *gorm.DB, cipher *crypto.Cipher) (*Security, error) {
	if db == nil || cipher == nil {
		return nil, ErrUnavailable
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&storage.AdminSecurity{ID: 1}).Error; err != nil {
		return nil, err
	}
	return &Security{db: db, cipher: cipher, now: time.Now, failures: make(map[string]failureWindow)}, nil
}

// Bind is called before a new auth service is made visible, including after a config reload.
func (sec *Security) Bind(s *Service) error {
	if s == nil {
		return sec.CheckLoginEnabled(false)
	}
	s.security = sec
	return nil
}

func (sec *Security) CheckLoginEnabled(enabled bool) error {
	if enabled {
		return nil
	}
	var state storage.AdminSecurity
	if err := sec.db.First(&state, 1).Error; err != nil {
		return ErrUnavailable
	}
	if state.Secret != "" {
		return ErrAuthRequired
	}
	return nil
}

func (sec *Security) revision() (uint64, error) {
	var state storage.AdminSecurity
	err := sec.db.Select("revision").First(&state, 1).Error
	return state.Revision, err
}

func (s *Service) SecurityStatus() (*SecurityStatus, error) {
	if s.security == nil {
		return nil, ErrUnavailable
	}
	var state storage.AdminSecurity
	db := s.security.db
	if err := db.First(&state, 1).Error; err != nil {
		return nil, ErrUnavailable
	}
	status := &SecurityStatus{Enabled: state.Secret != "", Remaining: len(strings.Fields(state.RecoveryHashes))}
	if err := db.Order("id DESC").Limit(20).Find(&status.Events).Error; err != nil {
		return nil, ErrUnavailable
	}
	return status, nil
}

// Bound the number of IP buckets. Excess new IPs share one bucket until space is available.
func (sec *Security) passwordBucket(ip string, now time.Time) string {
	if !now.Before(sec.sweepAt) {
		for k, f := range sec.failures {
			if !now.Before(f.until) {
				delete(sec.failures, k)
			}
		}
		sec.sweepAt = now.Add(time.Minute)
	}
	key := "ip:" + ip
	if _, exists := sec.failures[key]; !exists && len(sec.failures) >= 4096 {
		return "overflow"
	}
	return key
}

func (sec *Security) failed(key string, now time.Time) {
	f := sec.failures[key]
	if !now.Before(f.until) {
		f = failureWindow{until: now.Add(10 * time.Minute)}
	}
	f.count++
	if f.count == 5 {
		f.until = now.Add(10 * time.Minute)
	}
	sec.failures[key] = f
}

// Only fixed messages enter the log. A failed validation commits its event, never state changes.
func (s *Service) attempt(ip, username, password string, check func(*storage.AdminSecurity, time.Time) (string, error)) error {
	sec := s.security
	if sec == nil {
		return ErrUnavailable
	}
	sec.mu.Lock()
	defer sec.mu.Unlock()
	now := sec.now().UTC()
	ipKey := sec.passwordBucket(ip, now)
	for _, key := range []string{ipKey, "factor"} {
		if f := sec.failures[key]; f.count >= 5 && now.Before(f.until) {
			return ErrThrottled
		}
	}
	var denied error
	err := sec.db.Transaction(func(tx *gorm.DB) error {
		var state storage.AdminSecurity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&state, 1).Error; err != nil {
			return err
		}
		event := storage.AdminLoginEvent{IP: ip, At: now}
		if !s.credentialsOK(username, password) {
			denied = ErrCredentials
			event.Result = "密码错误"
			sec.failed(ipKey, now)
		} else {
			before := state
			event.Result, denied = check(&state, now)
			switch denied {
			case ErrInvalidCode:
				event.Result = "验证码错误"
				sec.failed("factor", now)
			case nil:
				if state != before {
					if err := tx.Save(&state).Error; err != nil {
						return err
					}
				}
				delete(sec.failures, ipKey)
				if event.Result != "" {
					delete(sec.failures, "factor")
				}
			default:
				return nil
			}
		}
		if event.Result == "" {
			return nil
		}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		if event.ID > 100 {
			return tx.Where("id <= ?", event.ID-100).Delete(&storage.AdminLoginEvent{}).Error
		}
		return nil
	})
	if err != nil {
		return ErrUnavailable
	}
	return denied
}

func (s *Service) LoginWithCode(username, password, code, ip string) (string, time.Time, error) {
	if s.security == nil {
		if !s.credentialsOK(username, password) {
			return "", time.Time{}, ErrCredentials
		}
		return s.issue(0)
	}
	var revision uint64
	err := s.attempt(ip, username, password, func(state *storage.AdminSecurity, now time.Time) (string, error) {
		revision = state.Revision
		if state.Secret == "" {
			return "登录成功", nil
		}
		if strings.TrimSpace(code) == "" {
			return "", ErrSecondFactor
		}
		recovery, err := s.security.consume(state, code, now)
		if recovery {
			return "恢复码登录", err
		}
		return "登录成功", err
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return s.issue(revision)
}

func (s *Service) StartSetup(password, ip, session string) (*Setup, error) {
	var setup Setup
	err := s.attempt(ip, s.username, password, func(state *storage.AdminSecurity, now time.Time) (string, error) {
		if state.Secret != "" {
			return "", ErrStateChanged
		}
		key, err := totp.Generate(totp.GenerateOpts{Issuer: "Upstream Hub", AccountName: s.username})
		if err != nil {
			return "", ErrUnavailable
		}
		encrypted, err := s.security.cipher.Encrypt(key.Secret())
		if err != nil {
			return "", ErrUnavailable
		}
		s.security.pending = &enrollment{session: sha256.Sum256([]byte(session)), encrypted: encrypted, until: now.Add(10 * time.Minute)}
		setup = Setup{URI: key.URL(), Secret: key.Secret()}
		return "", nil
	})
	if err != nil {
		return nil, err
	}
	return &setup, nil
}

func (s *Service) ChangeFactor(enable bool, password, code, ip, session string) (*Session, error) {
	var codes []string
	var revision uint64
	err := s.attempt(ip, s.username, password, func(state *storage.AdminSecurity, now time.Time) (string, error) {
		if enable == (state.Secret != "") {
			return "", ErrStateChanged
		}
		sec := s.security
		if enable {
			p := sec.pending
			if p == nil || !now.Before(p.until) || p.session != sha256.Sum256([]byte(session)) {
				return "", ErrSetupExpired
			}
			state.Secret = p.encrypted
		}
		if _, err := sec.consume(state, code, now); err != nil {
			return "", err
		}
		sec.pending = nil
		state.Revision++
		revision = state.Revision
		if !enable {
			*state = storage.AdminSecurity{ID: 1, Revision: revision}
			return "已关闭双重认证", nil
		}
		var err error
		codes, state.RecoveryHashes, err = newRecoveryCodes()
		if err != nil {
			return "", ErrUnavailable
		}
		return "已开启双重认证", nil
	})
	if err != nil {
		return nil, err
	}
	token, exp, err := s.issue(revision)
	if err != nil {
		return nil, ErrUnavailable
	}
	return &Session{Token: token, ExpiresAt: exp.Unix(), RecoveryCodes: codes}, nil
}

// Record the exact matching time step to reject replays even with one step of clock skew.
func (sec *Security) consume(state *storage.AdminSecurity, code string, now time.Time) (bool, error) {
	code = strings.TrimSpace(code)
	if len(code) == 6 {
		secret, err := sec.cipher.Decrypt(state.Secret)
		if err != nil || secret == "" {
			return false, ErrUnavailable
		}
		for _, step := range []int64{now.Unix() / 30, now.Unix()/30 - 1, now.Unix()/30 + 1} {
			if step <= state.LastStep {
				continue
			}
			want, err := totp.GenerateCode(secret, time.Unix(step*30, 0))
			if err != nil {
				return false, ErrUnavailable
			}
			if subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
				state.LastStep = step
				return false, nil
			}
		}
		return false, ErrInvalidCode
	}
	raw := strings.ReplaceAll(strings.ToUpper(code), "-", "")
	if len(raw) == 16 {
		hash := recoveryHash(raw)
		all := strings.Fields(state.RecoveryHashes)
		for i, item := range all {
			if subtle.ConstantTimeCompare([]byte(hash), []byte(item)) == 1 {
				state.RecoveryHashes = strings.Join(append(all[:i], all[i+1:]...), " ")
				return true, nil
			}
		}
	}
	return false, ErrInvalidCode
}

func recoveryHash(raw string) string {
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:])
}

func newRecoveryCodes() ([]string, string, error) {
	var codes, hashes []string
	for range 8 {
		var bytes [10]byte
		if _, err := rand.Read(bytes[:]); err != nil {
			return nil, "", err
		}
		raw := base32.StdEncoding.EncodeToString(bytes[:])
		codes = append(codes, raw[:4]+"-"+raw[4:8]+"-"+raw[8:12]+"-"+raw[12:])
		hashes = append(hashes, recoveryHash(raw))
	}
	return codes, strings.Join(hashes, " "), nil
}

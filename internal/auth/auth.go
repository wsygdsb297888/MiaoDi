// Package auth 认证管理器：口令 / 一次性 Token / 会话凭证 / 可信 IP。
// 含指数退避锁定、滑动续期、过期 GC。
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Manager 认证管理器（线程安全）。
type Manager struct {
	mu          sync.Mutex
	enabled     bool
	code        string
	maxAttempts int
	lockSeconds int
	tokenTTL    int
	wsTokenTTL  int
	sessionTTL  int

	fails      map[string]*failRec  // ip -> 失败记录
	qrTokens   map[string]time.Time // 二维码一次性 Token -> 过期时间
	wsTokens   map[string]time.Time // WS 连接 Token -> 过期时间
	sessions   map[string]time.Time // 会话凭证 -> 过期时间
	sessionOrd []string             // 会话凭证插入顺序（FIFO 淘汰用）
	trustedIPs map[string]time.Time // 可信 IP -> 过期时间
}

// 验证码长度边界：即使调用方绕过配置校验，也不允许出现空口令。
const (
	minCodeLength     = 4
	maxCodeLength     = 12
	defaultCodeLength = 4
)

// maxSessions 会话凭证数量上限。
//
// 每次 WS 连接都会颁发一个新凭证（客户端存 localStorage 用于免认证重连），
// 旧凭证在 24h TTL 内不会被回收。若连接频繁（反复刷新/重连），map 会单调膨胀。
// 超过上限时按插入顺序淘汰最旧的凭证——它们对应的客户端早已离线。
const maxSessions = 1024

type failRec struct {
	count       int
	lockedUntil time.Time
	strikes     int
	lastFailure time.Time
}

// backoffResetAfter 连续锁定计数在最后一次失败后的保留时长。
// 超过该时长再失败时重新从第一档开始，避免长期积累导致永久重罚。
const backoffResetAfter = time.Hour

// New 创建认证管理器。config 为取值函数（避免依赖具体配置类型）。
func New(get func(key string) (string, bool)) *Manager {
	getInt := func(key string, def int) int {
		if v, ok := get(key); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return n
			}
		}
		return def
	}
	getBool := func(key string, def bool) bool {
		if v, ok := get(key); ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "1", "true", "yes", "on":
				return true
			case "0", "false", "no", "off":
				return false
			}
		}
		return def
	}

	m := &Manager{
		enabled:     getBool("auth_enabled", true),
		maxAttempts: getInt("max_attempts", 3),
		lockSeconds: getInt("lock_seconds", 30),
		tokenTTL:    getInt("token_ttl", 300),
		wsTokenTTL:  getInt("ws_token_ttl", 120),
		sessionTTL:  getInt("session_ttl", 86400),
		fails:       map[string]*failRec{},
		qrTokens:    map[string]time.Time{},
		wsTokens:    map[string]time.Time{},
		sessions:    map[string]time.Time{},
		trustedIPs:  map[string]time.Time{},
	}

	if custom, ok := get("auth_code"); ok && strings.TrimSpace(custom) != "" {
		m.code = strings.TrimSpace(custom)
	} else {
		m.code = generateCode(clampCodeLength(getInt("code_length", defaultCodeLength)))
	}
	return m
}

// clampCodeLength 把口令长度限制在安全区间，防止空口令或超长口令。
func clampCodeLength(n int) int {
	if n < minCodeLength {
		return minCodeLength
	}
	if n > maxCodeLength {
		return maxCodeLength
	}
	return n
}

// NewFromMap 便于测试：从 map 构造。
func NewFromMap(cfg map[string]string) *Manager {
	return New(func(key string) (string, bool) {
		v, ok := cfg[key]
		return v, ok
	})
}

// generateCode 生成纯数字验证码（crypto/rand，避免弱随机）。
var bigTen = big.NewInt(10) // rand.Int 只读 max，可并发共享

func generateCode(length int) string {
	var b strings.Builder
	b.Grow(length)
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, bigTen)
		if err != nil {
			n = big.NewInt(0)
		}
		b.WriteString(strconv.Itoa(int(n.Int64())))
	}
	return b.String()
}

// Code 当前验证码。
func (m *Manager) Code() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.code
}

// RefreshCode 重新生成验证码；旧可信 IP / 会话凭证 / 未使用的二维码与
// WS Token 全部作废（防被蹭连，避免刷新后旧二维码仍能换票连入）。
func (m *Manager) RefreshCode(length int) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.code = generateCode(clampCodeLength(length))
	m.trustedIPs = map[string]time.Time{}
	m.sessions = map[string]time.Time{}
	m.sessionOrd = nil
	m.qrTokens = map[string]time.Time{}
	m.wsTokens = map[string]time.Time{}
	return m.code
}

// lockedUntil 返回该 IP 锁定截止时间；未锁定返回零值。调用方须持有 m.mu。
func (m *Manager) lockedUntil(ip string) time.Time {
	rec := m.fails[ip]
	if rec == nil {
		return time.Time{}
	}
	now := time.Now()
	if rec.lockedUntil.After(now) {
		return rec.lockedUntil
	}
	if !rec.lockedUntil.IsZero() {
		// 锁定已到期：只结束本轮锁定，保留 strikes 供下一次锁定继续翻倍。
		// 若在这里删除整条记录，指数退避在真实运行中永远不会升级。
		rec.lockedUntil = time.Time{}
		rec.count = 0
	}
	if !rec.lastFailure.IsZero() && now.Sub(rec.lastFailure) > backoffResetAfter {
		delete(m.fails, ip) // 长时间未再失败，重置退避档位
	}
	return time.Time{}
}

// CodeVerifyResult 验证码校验结果。
type CodeVerifyResult struct {
	OK           bool
	WSToken      string // OK=true 时颁发
	Error        string // "locked" | "wrong_code"
	Remain       int    // locked 时剩余秒数
	AttemptsLeft int    // wrong_code 时剩余次数
}

// VerifyCode 校验验证码。
func (m *Manager) VerifyCode(ip, code string) CodeVerifyResult {
	m.mu.Lock()
	defer m.mu.Unlock()

	if until := m.lockedUntil(ip); !until.IsZero() {
		// 锁定期内继续尝试也属于失败，刷新 lastFailure，
		// 防止持续攻击一小时后被退避衰减逻辑“洗白”。
		if rec := m.fails[ip]; rec != nil {
			rec.lastFailure = time.Now()
		}
		return CodeVerifyResult{Error: "locked",
			Remain: int(until.Sub(time.Now()).Seconds()) + 1}
	}

	// 认证关闭时任意验证码直接通过；否则恒定时间比较防时序攻击
	if !m.enabled ||
		subtle.ConstantTimeCompare([]byte(strings.TrimSpace(code)), []byte(m.code)) == 1 {
		delete(m.fails, ip) // 成功后清除错误记录
		m.trustIP(ip)
		return CodeVerifyResult{OK: true, WSToken: m.issueWSTokenLocked()}
	}

	rec := m.fails[ip]
	if rec == nil {
		rec = &failRec{}
		m.fails[ip] = rec
	}
	rec.count++
	rec.lastFailure = time.Now()
	if rec.count >= m.maxAttempts {
		// 指数退避：锁定时长随连续锁定次数翻倍，上限 10 分钟。
		// 钳制指数，避免 strikes 长期累积后移位溢出成负数。
		exp := rec.strikes
		if exp > 10 {
			exp = 10
		}
		remain := m.lockSeconds * (1 << exp)
		if remain < 0 {
			remain = 0
		}
		if remain > 600 {
			remain = 600
		}
		rec.lockedUntil = time.Now().Add(time.Duration(remain) * time.Second)
		rec.count = 0
		if rec.strikes < 10 {
			rec.strikes++
		}
		return CodeVerifyResult{Error: "locked", Remain: remain}
	}
	return CodeVerifyResult{Error: "wrong_code", AttemptsLeft: m.maxAttempts - rec.count}
}

// ---------- 一次性 Token ----------

// IssueQRToken 生成二维码专用一次性 Token。
func (m *Manager) IssueQRToken() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	token := randToken(16)
	m.qrTokens[token] = time.Now().Add(time.Duration(m.tokenTTL) * time.Second)
	m.gcLocked(m.qrTokens)
	return token
}

// RevokeQRTokens 吊销所有尚未使用的二维码一次性 Token（手动刷新二维码时调用）。
// 不影响已换出的 ws_token、会话凭证和已连接设备。
func (m *Manager) RevokeQRTokens() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.qrTokens = map[string]time.Time{}
}

// ConsumeQRToken 消费二维码 Token（一次性）。成功返回 ws_token，失败返回 ""。
func (m *Manager) ConsumeQRToken(token string) string {
	if token == "" {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	expire, ok := m.qrTokens[token]
	if !ok {
		return ""
	}
	delete(m.qrTokens, token)
	if expire.Before(time.Now()) {
		return ""
	}
	return m.issueWSTokenLocked()
}

// issueWSTokenLocked 颁发一次性 WS Token。调用方须持有 m.mu。
func (m *Manager) issueWSTokenLocked() string {
	token := randToken(16)
	m.wsTokens[token] = time.Now().Add(time.Duration(m.wsTokenTTL) * time.Second)
	m.gcLocked(m.wsTokens)
	return token
}

// ValidateWSToken 校验并消费 ws_token（一次性）。
func (m *Manager) ValidateWSToken(token string) bool {
	if token == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	expire, ok := m.wsTokens[token]
	if !ok {
		return false
	}
	delete(m.wsTokens, token)
	return expire.After(time.Now()) || expire.Equal(time.Now())
}

// ---------- 会话凭证（可复用，滑动续期） ----------

// IssueSessionToken 颁发可复用会话凭证。
func (m *Manager) IssueSessionToken() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	token := randToken(32)
	m.sessions[token] = time.Now().Add(time.Duration(m.sessionTTL) * time.Second)
	m.sessionOrd = append(m.sessionOrd, token)
	m.gcLocked(m.sessions)
	m.evictSessionsLocked()
	return token
}

// evictSessionsLocked 会话数超限时按插入顺序淘汰最旧的凭证。
// 调用方须持有 m.mu。
func (m *Manager) evictSessionsLocked() {
	if len(m.sessions) <= maxSessions {
		return
	}
	// 先压缩 sessionOrd：剔除已过期/已吊销的条目，避免无限增长
	alive := m.sessionOrd[:0]
	for _, t := range m.sessionOrd {
		if _, ok := m.sessions[t]; ok {
			alive = append(alive, t)
		}
	}
	m.sessionOrd = alive

	for len(m.sessions) > maxSessions && len(m.sessionOrd) > 0 {
		oldest := m.sessionOrd[0]
		m.sessionOrd = m.sessionOrd[1:]
		delete(m.sessions, oldest)
	}
}

// ValidateSessionToken 校验会话凭证（不消费，滑动续期）。
func (m *Manager) ValidateSessionToken(token string) bool {
	if token == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	expire, ok := m.sessions[token]
	if !ok || expire.Before(time.Now()) {
		return false
	}
	m.sessions[token] = time.Now().Add(time.Duration(m.sessionTTL) * time.Second)
	return true
}

// RevokeSessionToken 吊销会话凭证。
func (m *Manager) RevokeSessionToken(token string) {
	if token == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, token)
	// sessionOrd 中的残留由 evictSessionsLocked 压缩，此处无需线性扫描
}

// ---------- 可信 IP 记忆 ----------

// trustIP 记录可信 IP（滑动续期）。调用方须持有 m.mu。
func (m *Manager) trustIP(ip string) {
	if ip == "" {
		return
	}
	m.trustedIPs[ip] = time.Now().Add(time.Duration(m.sessionTTL) * time.Second)
	m.gcLocked(m.trustedIPs)
}

// TrustIP 公开别名（websocket/routes 调用）。
func (m *Manager) TrustIP(ip string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trustIP(ip)
}

// IsIPTrusted 校验 IP 是否可信（滑动续期：使用即延长）。
func (m *Manager) IsIPTrusted(ip string) bool {
	if ip == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	expire, ok := m.trustedIPs[ip]
	if !ok || expire.Before(time.Now()) {
		return false
	}
	m.trustedIPs[ip] = time.Now().Add(time.Duration(m.sessionTTL) * time.Second)
	return true
}

// UntrustIP 移除可信 IP。
func (m *Manager) UntrustIP(ip string) {
	if ip == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.trustedIPs, ip)
}

// UntrustAllIPs 移除全部可信 IP（测试用）。
func (m *Manager) UntrustAllIPs() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trustedIPs = map[string]time.Time{}
}

// BackoffStrikesFor 测试辅助：返回该 IP 的 strikes 计数。
func (m *Manager) BackoffStrikesFor(ip string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec := m.fails[ip]; rec != nil {
		return rec.strikes
	}
	return 0
}

// ExpireLockFor 测试辅助：把锁定截止时间改到过去，让下一次校验走真实的
// “锁已到期”分支（而不是仅清空 lockedUntil 的测试捷径）。
func (m *Manager) ExpireLockFor(ip string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec := m.fails[ip]; rec != nil {
		rec.lockedUntil = time.Now().Add(-time.Second)
	}
}

// gcLocked 清理过期 token，防止 map 无限膨胀。调用方须持有 m.mu。
func (m *Manager) gcLocked(mapping map[string]time.Time) {
	now := time.Now()
	for k, v := range mapping {
		if v.Before(now) {
			delete(mapping, k)
		}
	}
}

// randToken 生成 url-safe 随机 Token（对齐 Python secrets.token_urlsafe(n)）。
func randToken(n int) string {
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

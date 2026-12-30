// Package config 配置管理：.env 文件 + CATDB_ 前缀环境变量，默认值与 Python 版对齐。
package config

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Defaults 与 Python 版 app/config.py DEFAULTS 一一对应。
const (
	DefaultPort          = 5000
	DefaultHotkey        = "f9"
	DefaultAuthEnabled   = true
	DefaultCodeLength    = 4
	DefaultMaxAttempts   = 3
	DefaultLockSeconds   = 30
	DefaultTokenTTL      = 300   // 二维码一次性 Token 有效期（秒）
	DefaultWSTokenTTL    = 120   // WebSocket 连接 Token 有效期（秒）
	DefaultWSIdleSeconds = 120   // WebSocket 空闲超时（秒）
	DefaultSessionTTL    = 86400 // 会话凭证有效期（秒）
	DefaultQRImage       = "catdb_qr.png"
)

// Config 运行时配置（加载后可被端口探测结果写回）。
type Config struct {
	Port          int
	Hotkey        string
	AuthEnabled   bool
	AuthCode      string
	CodeLength    int
	MaxAttempts   int
	LockSeconds   int
	TokenTTL      int
	WSTokenTTL    int
	WSIdleSeconds float64
	SessionTTL    int
	QRImage       string

	// Warnings 加载期间发现的配置问题（如取值非法、已回退默认值）。
	// main 启动时打印，避免"写错了却静默生效"。
	Warnings []string
}

// DataDir 返回可持久化数据目录：源码态 = 项目根；exe 态 = exe 所在目录。
// 与 Python 版 get_data_dir() 语义一致。
func DataDir() string {
	if exe, err := os.Executable(); err == nil {
		// go run / go test 时 os.Executable 指向临时目录，此时退回工作目录
		dir := filepath.Dir(exe)
		if !strings.Contains(strings.ToLower(dir), strings.ToLower(os.TempDir())) {
			return dir
		}
	}
	wd, _ := os.Getwd()
	return wd
}

// Load 加载配置，合并顺序：默认值 < .env < 环境变量。
func Load() *Config {
	loadDotEnv(filepath.Join(DataDir(), ".env"))

	c := &Config{
		Port:        DefaultPort,
		Hotkey:      DefaultHotkey,
		AuthEnabled: DefaultAuthEnabled,
		CodeLength:  DefaultCodeLength,
		MaxAttempts: DefaultMaxAttempts,
		LockSeconds: DefaultLockSeconds,
		TokenTTL:    DefaultTokenTTL,
		WSTokenTTL:  DefaultWSTokenTTL,
		SessionTTL:  DefaultSessionTTL,
		QRImage:     DefaultQRImage,
	}

	c.Port = getInt("CATDB_PORT", c.Port)
	c.CodeLength = getInt("CATDB_CODE_LENGTH", c.CodeLength)
	c.MaxAttempts = getInt("CATDB_MAX_ATTEMPTS", c.MaxAttempts)
	c.LockSeconds = getInt("CATDB_LOCK_SECONDS", c.LockSeconds)
	c.TokenTTL = getInt("CATDB_TOKEN_TTL", c.TokenTTL)
	c.WSTokenTTL = getInt("CATDB_WS_TOKEN_TTL", c.WSTokenTTL)
	c.SessionTTL = getInt("CATDB_SESSION_TTL", c.SessionTTL)
	c.Hotkey = strings.TrimSpace(getStr("CATDB_HOTKEY", c.Hotkey))
	c.AuthCode = strings.TrimSpace(getStr("CATDB_AUTH_CODE", ""))
	c.QRImage = strings.TrimSpace(getStr("CATDB_QR_IMAGE", c.QRImage))
	if v, ok := os.LookupEnv("CATDB_WS_IDLE_SECONDS"); ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			c.WSIdleSeconds = f
		} else {
			c.WSIdleSeconds = DefaultWSIdleSeconds
			c.Warnings = append(c.Warnings, fmt.Sprintf(
				"CATDB_WS_IDLE_SECONDS=%q 无法解析，已使用默认值 %d", v, DefaultWSIdleSeconds))
		}
	} else {
		c.WSIdleSeconds = DefaultWSIdleSeconds
	}
	// 认证开关：只认明确的开关值，无法识别的取值保持默认（开启）并告警。
	// 旧实现把所有非"开启值"（含拼写错误如 "ture"）都当成关闭，
	// 用户手误即可静默关闭认证，属于 fail-open。
	if auth := os.Getenv("CATDB_AUTH_ENABLED"); strings.TrimSpace(auth) != "" {
		switch strings.ToLower(strings.TrimSpace(auth)) {
		case "1", "true", "yes", "on":
			c.AuthEnabled = true
		case "0", "false", "no", "off":
			c.AuthEnabled = false
		default:
			c.Warnings = append(c.Warnings, fmt.Sprintf(
				"CATDB_AUTH_ENABLED=%q 无法识别，已按默认值 true（开启认证）处理；"+
					"如需关闭请显式填写 false", auth))
		}
	}
	c.validate()
	return c
}

// validate 校验数值型配置。认证口令长度等值直接关系到能否被绕过，
// 非法值必须回退默认并告警，不能静默生效。
func (c *Config) validate() {
	c.checkInt("CATDB_CODE_LENGTH", &c.CodeLength, 4, 12, DefaultCodeLength)
	c.checkInt("CATDB_MAX_ATTEMPTS", &c.MaxAttempts, 1, 100, DefaultMaxAttempts)
	c.checkInt("CATDB_LOCK_SECONDS", &c.LockSeconds, 0, 3600, DefaultLockSeconds)
	c.checkInt("CATDB_TOKEN_TTL", &c.TokenTTL, 1, 86400, DefaultTokenTTL)
	c.checkInt("CATDB_WS_TOKEN_TTL", &c.WSTokenTTL, 1, 86400, DefaultWSTokenTTL)
	c.checkInt("CATDB_SESSION_TTL", &c.SessionTTL, 1, 31536000, DefaultSessionTTL)

	// 0 = 禁用空闲清理；负数沿用禁用语义，但给出告警。
	if math.IsNaN(c.WSIdleSeconds) || math.IsInf(c.WSIdleSeconds, 0) || c.WSIdleSeconds < 0 {
		c.Warnings = append(c.Warnings, fmt.Sprintf(
			"CATDB_WS_IDLE_SECONDS=%v 非法，已按 0（禁用空闲清理）处理", c.WSIdleSeconds))
		c.WSIdleSeconds = 0
	} else if c.WSIdleSeconds > 86400 {
		c.Warnings = append(c.Warnings, fmt.Sprintf(
			"CATDB_WS_IDLE_SECONDS=%v 超过上限 86400，已按 86400 处理", c.WSIdleSeconds))
		c.WSIdleSeconds = 86400
	}
}

// checkInt 范围校验，非法时回退默认值并记录告警。
func (c *Config) checkInt(name string, v *int, min, max, def int) {
	if *v < min || *v > max {
		c.Warnings = append(c.Warnings, fmt.Sprintf(
			"%s=%d 超出范围 [%d, %d]，已使用默认值 %d", name, *v, min, max, def))
		*v = def
	}
}

// QRPath 二维码图片完整路径。
func (c *Config) QRPath() string {
	return filepath.Join(DataDir(), c.QRImage)
}

func getStr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func getInt(key string, def int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return def
	}
	return v
}

// loadDotEnv 极简 .env 解析（KEY=VALUE，# 注释，支持行内注释），未安装/无文件时静默跳过。
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.Index(line, "#"); i > 0 && !strings.Contains(line[:i], `"`) {
			// 行内注释：仅当 # 前有空格时才截断，避免误伤值中的 #
			if strings.HasSuffix(line[:i], " ") {
				line = strings.TrimSpace(line[:i])
			}
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		val = strings.Trim(val, `"'`)
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
}

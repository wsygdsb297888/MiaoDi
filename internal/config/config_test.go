package config

import (
	"os"
	"strings"
	"testing"
)

// withEnv 设置环境变量并在测试结束时还原。
func withEnv(t *testing.T, key, val string) {
	t.Helper()
	old, had := os.LookupEnv(key)
	if err := os.Setenv(key, val); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

// ---------- CATDB_AUTH_ENABLED 解析 ----------

func TestAuthEnabledExplicitValues(t *testing.T) {
	cases := map[string]bool{
		"true":  true,
		"1":     true,
		"yes":   true,
		"on":    true,
		"TRUE":  true,
		" On ":  true,
		"false": false,
		"0":     false,
		"no":    false,
		"off":   false,
		"FALSE": false,
	}
	for val, want := range cases {
		val, want := val, want
		t.Run(val, func(t *testing.T) {
			withEnv(t, "CATDB_AUTH_ENABLED", val)
			c := Load()
			if c.AuthEnabled != want {
				t.Fatalf("%q → AuthEnabled=%v，期望 %v", val, c.AuthEnabled, want)
			}
			if len(c.Warnings) != 0 {
				t.Fatalf("合法取值不应告警: %v", c.Warnings)
			}
		})
	}
}

// 拼写错误必须 fail-closed：保持认证开启并给出警告，而不是静默关闭。
func TestAuthEnabledTyposFailClosed(t *testing.T) {
	for _, val := range []string{"ture", "flase", "enable", "disabled", "2", "y"} {
		val := val
		t.Run(val, func(t *testing.T) {
			withEnv(t, "CATDB_AUTH_ENABLED", val)
			c := Load()
			if !c.AuthEnabled {
				t.Fatalf("%q 无法识别，认证应保持开启（fail-closed）", val)
			}
			if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "CATDB_AUTH_ENABLED") {
				t.Fatalf("应产生一条配置警告，实际: %v", c.Warnings)
			}
		})
	}
}

func TestAuthEnabledUnsetUsesDefault(t *testing.T) {
	old, had := os.LookupEnv("CATDB_AUTH_ENABLED")
	_ = os.Unsetenv("CATDB_AUTH_ENABLED")
	t.Cleanup(func() {
		if had {
			_ = os.Setenv("CATDB_AUTH_ENABLED", old)
		}
	})
	c := Load()
	if c.AuthEnabled != DefaultAuthEnabled {
		t.Fatalf("未设置应取默认 %v，实际 %v", DefaultAuthEnabled, c.AuthEnabled)
	}
	if len(c.Warnings) != 0 {
		t.Fatalf("未设置不应告警: %v", c.Warnings)
	}
}

// 口令长度为 0 会让空口令与空验证码比较相等，必须回退默认值。
func TestInvalidCodeLengthFallsBack(t *testing.T) {
	for _, val := range []string{"0", "-1", "3", "13"} {
		val := val
		t.Run(val, func(t *testing.T) {
			withEnv(t, "CATDB_CODE_LENGTH", val)
			c := Load()
			if c.CodeLength != DefaultCodeLength {
				t.Fatalf("CodeLength=%d，期望回退到 %d", c.CodeLength, DefaultCodeLength)
			}
			if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "CATDB_CODE_LENGTH") {
				t.Fatalf("应产生一条 CODE_LENGTH 告警，实际: %v", c.Warnings)
			}
		})
	}
}

func TestInvalidNumericConfigFallsBack(t *testing.T) {
	withEnv(t, "CATDB_MAX_ATTEMPTS", "0")
	withEnv(t, "CATDB_LOCK_SECONDS", "-1")
	withEnv(t, "CATDB_TOKEN_TTL", "0")
	c := Load()
	if c.MaxAttempts != DefaultMaxAttempts {
		t.Fatalf("MaxAttempts=%d", c.MaxAttempts)
	}
	if c.LockSeconds != DefaultLockSeconds {
		t.Fatalf("LockSeconds=%d", c.LockSeconds)
	}
	if c.TokenTTL != DefaultTokenTTL {
		t.Fatalf("TokenTTL=%d", c.TokenTTL)
	}
	if len(c.Warnings) != 3 {
		t.Fatalf("应有 3 条告警，实际: %v", c.Warnings)
	}
}

func TestNegativeIdleSecondsDisablesTimeout(t *testing.T) {
	withEnv(t, "CATDB_WS_IDLE_SECONDS", "-5")
	c := Load()
	if c.WSIdleSeconds != 0 {
		t.Fatalf("WSIdleSeconds=%v，期望 0（禁用）", c.WSIdleSeconds)
	}
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "CATDB_WS_IDLE_SECONDS") {
		t.Fatalf("应产生空闲超时告警，实际: %v", c.Warnings)
	}
}

func TestNaNIdleSecondsDisablesTimeout(t *testing.T) {
	withEnv(t, "CATDB_WS_IDLE_SECONDS", "NaN")
	c := Load()
	if c.WSIdleSeconds != 0 {
		t.Fatalf("WSIdleSeconds=%v，期望 0（禁用）", c.WSIdleSeconds)
	}
	if len(c.Warnings) != 1 {
		t.Fatalf("应产生一条告警，实际: %v", c.Warnings)
	}
}

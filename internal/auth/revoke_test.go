package auth

import "testing"

func TestRevokeQRTokens(t *testing.T) {
	m := NewFromMap(map[string]string{"auth_enabled": "true", "auth_code": "1234"})
	tok := m.IssueQRToken()
	if tok == "" {
		t.Fatal("应签发二维码 token")
	}
	m.RevokeQRTokens()
	if got := m.ConsumeQRToken(tok); got != "" {
		t.Fatalf("吊销后旧二维码 token 不应再换到 ws_token，实际 %q", got)
	}
	// 新签发的二维码不受影响
	tok2 := m.IssueQRToken()
	if got := m.ConsumeQRToken(tok2); got == "" {
		t.Fatal("吊销后新签发的二维码 token 应正常可用")
	}
}

package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"doumao/internal/auth"
)

func BenchmarkStatusEndpoint(b *testing.B) {
	cfg := makeCfg(true)
	deps := NewDeps(cfg, auth.NewFromMap(map[string]string{"auth_enabled": "true", "auth_code": "1234"}))
	defer deps.Close()
	mux := http.NewServeMux()
	srv := httptest.NewServer(NewHandler(mux, deps))
	defer srv.Close()
	if r, err := http.Get(srv.URL + "/__status"); err == nil {
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, err := http.Get(srv.URL + "/__status")
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
	}
}

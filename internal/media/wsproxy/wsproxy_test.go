package wsproxy

import "testing"

func TestParseWSProxyURL(t *testing.T) {
	if !IsWSProxyURL("trojan://pass@example.com:443?path=/ws") {
		t.Fatal("expected IsWSProxyURL true for trojan")
	}
	if IsWSProxyURL("http://127.0.0.1:8080") {
		t.Fatal("expected IsWSProxyURL false for http")
	}

	tc, err := ParseURL("trojan://secretpass@proxy.example.com:443?type=ws&path=/trojan&host=cdn.example.com&sni=sni.example.com")
	if err != nil {
		t.Fatalf("ParseURL trojan failed: %v", err)
	}
	if tc.Scheme != "trojan" || tc.Port != 443 || len(tc.Secret) != 56 || tc.Path != "/trojan" || tc.SNI != "sni.example.com" {
		t.Fatalf("unexpected trojan config: %+v", tc)
	}

	vc, err := ParseURL("vless://11111111-2222-3333-4444-555555555555@proxy.example.com:8443?security=none&path=/vless")
	if err != nil {
		t.Fatalf("ParseURL vless failed: %v", err)
	}
	if vc.Scheme != "vless" || vc.Port != 8443 || len(vc.Secret) != 16 || vc.UseTLS {
		t.Fatalf("unexpected vless config: %+v", vc)
	}
}

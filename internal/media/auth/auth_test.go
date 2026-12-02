package auth

import "testing"

func TestParseNetscapeAndStore(t *testing.T) {
	raw := `# Netscape HTTP Cookie File
.example.com	TRUE	/	TRUE	1893456000	sid	val1
#HttpOnly_.example.com	TRUE	/	FALSE	0	token	val2
`
	s := NewStore()
	s.LoadMemory(map[string]string{"x.txt": raw})

	got := s.Get("x")
	if len(got) != 2 {
		t.Fatalf("expected 2 cookies, got %d", len(got))
	}
	if got[0].Name != "sid" || got[0].Value != "val1" || !got[0].Secure {
		t.Fatalf("unexpected first cookie: %+v", got[0])
	}
	if got[1].Name != "token" || !got[1].HttpOnly {
		t.Fatalf("unexpected second cookie: %+v", got[1])
	}
	if hdr := s.CookieHeader("x"); hdr != "sid=val1; token=val2" {
		t.Fatalf("unexpected CookieHeader: %q", hdr)
	}
}

package audit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckLocalHTTP_RejectsNonLoopbackURLs(t *testing.T) {
	badURLs := []string{
		"https://example.com",
		"http://127.0.0.1.evil.com",
		"http://169.254.169.254/latest/meta-data",
		"ftp://localhost:8081",
		"http://192.168.1.10:8081",
		"http://[::ffff:8.8.8.8]:8081",
	}
	for _, raw := range badURLs {
		_, err := CheckLocalHTTP(context.Background(), raw)
		if err == nil {
			t.Errorf("CheckLocalHTTP(%q) = nil error, want loopback rejection", raw)
			continue
		}
		if !strings.Contains(strings.ToLower(err.Error()), "loopback") &&
			!strings.Contains(strings.ToLower(err.Error()), "scheme") {
			t.Errorf("CheckLocalHTTP(%q) error = %q, want loopback/scheme error", raw, err.Error())
		}
	}
}

func TestCheckLocalHTTP_InspectsHeadersCORSAndCookies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Powered-By", "Express")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Add("Set-Cookie", "sid=abc123; Path=/")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer srv.Close()

	res, err := CheckLocalHTTP(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("CheckLocalHTTP(%q) failed: %v", srv.URL, err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("StatusCode = %d, want 200", res.StatusCode)
	}
	joined := strings.Join(res.Findings, "\n")
	for _, want := range []string{
		"Content-Security-Policy",
		"X-Content-Type-Options",
		"X-Powered-By",
		"Access-Control-Allow-Origin",
		"HttpOnly",
		"SameSite",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected finding mentioning %q, got:\n%s", want, joined)
		}
	}
}

func TestSummarizeNPMAuditJSON(t *testing.T) {
	sample := `{
		"metadata": {
			"vulnerabilities": {"info": 0, "low": 1, "moderate": 2, "high": 2, "critical": 1, "total": 6}
		},
		"vulnerabilities": {
			"bad-pkg": {"name": "bad-pkg", "severity": "critical", "via": ["Prototype Pollution"]},
			"warn-pkg": {"name": "warn-pkg", "severity": "high", "via": [{"title": "SSRF in fetch"}]}
		}
	}`
	summary := SummarizeNPMAuditJSON([]byte(sample))
	for _, want := range []string{"critical=1", "high=2", "bad-pkg", "warn-pkg"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary missing %q:\n%s", want, summary)
		}
	}
}

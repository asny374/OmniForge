package updater

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestBug023DefaultHTTPClientRejectsHTTPSDowngradeRedirect(t *testing.T) {
	c := defaultHTTPClient(5 * time.Second)
	if c.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect policy on defaultHTTPClient")
	}
	prevURL, _ := url.Parse("https://github.com/asny374/OmniForge/releases/latest")
	nextHTTP, _ := url.Parse("http://insecure.example.com/payload.zip")
	nextHTTPS, _ := url.Parse("https://objects.githubusercontent.com/payload.zip")

	errDowngrade := c.CheckRedirect(&http.Request{URL: nextHTTP}, []*http.Request{{URL: prevURL}})
	if errDowngrade == nil {
		t.Fatal("expected HTTPS -> HTTP redirect to be rejected")
	}
	errHTTPS := c.CheckRedirect(&http.Request{URL: nextHTTPS}, []*http.Request{{URL: prevURL}})
	if errHTTPS != nil {
		t.Fatalf("expected HTTPS -> HTTPS redirect to be allowed, got: %v", errHTTPS)
	}
}

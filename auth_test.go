package sapi

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRPCTokenAuthenticate(t *testing.T) {
	tests := []struct {
		name   string
		id     int64
		secret string
		window int64
		unix   int64
		want   string
	}{
		{"default window", 1, "some-secret", 0, 1000, "1-" + HOTPByCounter("some-secret", 8)},
		{"id is part of the token", 4711, "my-secret", 0, 12000, "4711-" + HOTPByCounter("my-secret", 100)},
		{"custom window", 7, "my-secret", 10, 1000, "7-" + HOTPByCounter("my-secret", 100)},
		{"known vector", 1, "some-secret", 0, 8 * 120, "1-60a8796e6d94b2a21c98d36d7a171b5eeeb8fa79"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := NewRPCTokenAuthenticator(tt.id, tt.secret).WithClock(func() time.Time { return time.Unix(tt.unix, 0) })
			if tt.window != 0 {
				a = a.WithWindow(tt.window)
			}
			h := a.Authenticate()
			if len(h) != 1 || h[RPCTokenHeader] != tt.want {
				t.Fatalf("headers = %v, want only rpctoken=%s", h, tt.want)
			}
		})
	}
}

func TestRPCTokenAuthenticatorWithRealClock(t *testing.T) {
	h := NewRPCTokenAuthenticator(1, "some-secret").Authenticate()
	id, tok, ok := strings.Cut(h["rpctoken"], "-")
	if !ok || id != "1" {
		t.Fatalf("token = %q", h["rpctoken"])
	}
	for _, valid := range HOTPByTimeWindow("some-secret", 120, time.Now().Unix(), -1, 1) {
		if valid == tok {
			return
		}
	}
	t.Fatal("token is not in the current window range")
}

func TestRPCTokenAuthenticatorHidesSecret(t *testing.T) {
	const secret = "hunter2-secret"
	a := NewRPCTokenAuthenticator(5, secret)
	for name, v := range map[string]any{"pointer": a, "value": *a, "struct in struct": struct{ Auth *RPCTokenAuthenticator }{a}} {
		out := printEveryWay(t, v)
		for _, verb := range []string{"%d", "%t", "%o", "%b", "%e", "%x", "%X", "%c", "%U", "%p", "%T", "%+v", "%#v", "%08.3f"} {
			out += fmt.Sprintf(verb+"|", v)
		}
		for _, bad := range []string{"hunter2", secret, fmt.Sprintf("%x", secret), fmt.Sprintf("%v", []byte(secret)), fmt.Sprintf("%v", []byte(secret)[:4])} {
			if strings.Contains(out, bad) {
				t.Fatalf("%s: secret form %q leaked in: %s", name, bad, out)
			}
		}
	}
	if !strings.Contains(a.String(), "5") {
		t.Fatal("id missing")
	}
}

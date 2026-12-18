package sapi

import (
	"regexp"
	"testing"
)

// The vectors were derived with Node's crypto (createHmac('sha1', utf8 key)
// over an 8-byte big-endian counter), independently of this package; the
// non-ASCII one is the golden vector of the public Node SDK's tests.
func TestHOTPByCounter(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		counter uint64
		want    string
	}{
		{"node sdk golden vector, non-ASCII key as UTF-8", "sëcrét-café-🔑", 42, "dc631268d43d625047ec064f8579148d3d7da25e"},
		{"counter zero", "my-secret", 0, "0c72e992bbbd2406caf62d186657fa0e72400aac"},
		{"counter 100", "my-secret", 100, "78290d7a38bb7ef2f950f8332018dc7880e3db10"},
		{"counter above 32 bits uses all 8 bytes", "my-secret", 4294967296, "af98595429934cc7fa21d85a2ae132f16bfbeb2e"},
		{"test-key 42", "test-key", 42, "381630fb79ccb67167e03a92a56cb96485d6f958"},
		{"window counter of the node authenticator test", "some-secret", 8, "60a8796e6d94b2a21c98d36d7a171b5eeeb8fa79"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HOTPByCounter(tt.key, tt.counter)
			if got != tt.want {
				t.Fatalf("HOTPByCounter(%q, %d) = %s, want %s", tt.key, tt.counter, got, tt.want)
			}
		})
	}
}

func TestHOTPNotTheASCIIDigest(t *testing.T) {
	// The digest the buggy ASCII key encoding of the Node SDK produced.
	if got := HOTPByCounter("sëcrét-café-🔑", 42); got == "c4e7e1a05ab993c2ed5f21bfbe535e634092ef50" {
		t.Fatal("key was not encoded as UTF-8")
	}
}

func TestHOTPFormat(t *testing.T) {
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(HOTPByCounter("k", 1)) {
		t.Fatal("not 40 hex characters")
	}
	if HOTPByCounter("k", 1) == HOTPByCounter("k", 2) {
		t.Fatal("different counters gave the same token")
	}
}

func TestHOTPByTime(t *testing.T) {
	tests := []struct {
		name            string
		window, ts      int64
		wantCounter     uint64
		wantSameAsStart bool
	}{
		{"floor(1000/120) = 8", 120, 1000, 8, false},
		{"start of window", 120, 960, 8, false},
		{"last second of window", 120, 1079, 8, false},
		{"next window", 120, 1080, 9, false},
		{"epoch", 120, 0, 0, false},
		{"zero window is treated as one second", 0, 77, 77, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, want := HOTPByTime("my-secret", tt.window, tt.ts), HOTPByCounter("my-secret", tt.wantCounter); got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		})
	}
}

func TestHOTPByTimeWindow(t *testing.T) {
	got := HOTPByTimeWindow("my-secret", 120, 1000, -1, 1)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	for shift, counter := range map[int]uint64{-1: 7, 0: 8, 1: 9} {
		if got[shift] != HOTPByCounter("my-secret", counter) {
			t.Errorf("shift %d does not match counter %d", shift, counter)
		}
	}
}

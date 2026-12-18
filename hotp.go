package sapi

import (
	"crypto/hmac"
	"crypto/sha1" // SAPI defines the rpctoken as HMAC-SHA1.
	"encoding/binary"
	"encoding/hex"
)

// HOTPByCounter returns the full HMAC-SHA1 digest (40 hex characters) of the
// 8-byte big-endian counter, keyed with the UTF-8 bytes of key. Unlike
// RFC 4226 it does not truncate to a few digits.
func HOTPByCounter(key string, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, []byte(key))
	mac.Write(buf[:])
	return hex.EncodeToString(mac.Sum(nil))
}

// HOTPByTime returns HOTPByCounter(key, timestamp/window), with timestamp in
// unix seconds and window in seconds. A window below 1 is treated as 1.
// Client and server clocks must be within one window of each other.
func HOTPByTime(key string, window, timestamp int64) string {
	return HOTPByCounter(key, counterFor(window, timestamp))
}

// HOTPByTimeWindow returns the tokens for the counters around the one of
// timestamp, keyed by their shift (min..max inclusive). It is meant for
// server-side validation that tolerates clock drift.
func HOTPByTimeWindow(key string, window, timestamp int64, minShift, maxShift int) map[int]string {
	base := counterFor(window, timestamp)
	out := make(map[int]string, maxShift-minShift+1)
	for shift := minShift; shift <= maxShift; shift++ {
		c := int64(base) + int64(shift)
		if c < 0 {
			c = 0
		}
		out[shift] = HOTPByCounter(key, uint64(c))
	}
	return out
}

func counterFor(window, timestamp int64) uint64 {
	if window < 1 {
		window = 1
	}
	if timestamp < 0 {
		return 0
	}
	return uint64(timestamp / window)
}

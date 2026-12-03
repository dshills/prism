package notify

import (
	"crypto/hmac"
	"encoding/hex"
	"errors"
	"strconv"
	"time"
)

// ErrBadAck is returned for an acknowledgement whose signature or
// timestamp does not check out.
var ErrBadAck = errors.New("notify: bad acknowledgement signature")

// VerifyAck checks a subscriber's signed acknowledgement: sig must be the
// Signature of body at ts (Unix seconds, as a decimal string) under secret,
// and ts must be within maxSkew of now.
func VerifyAck(secret []byte, ts, sig string, body []byte, now time.Time, maxSkew time.Duration) error {
	sent, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ErrBadAck
	}
	skew := now.Sub(time.Unix(sent, 0))
	if skew < -maxSkew || skew > maxSkew {
		return ErrBadAck
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return ErrBadAck
	}
	want, _ := hex.DecodeString(Signature(secret, sent, body))
	if !hmac.Equal(got, want) {
		return ErrBadAck
	}
	return nil
}

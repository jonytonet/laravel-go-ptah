// Package totp implements the one-time codes of an authenticator app (RFC
// 6238): six digits, every thirty seconds, with SHA-1.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"

	"github.com/skip2/go-qrcode"
)

const step = 30

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// Secret is a new random secret, as the app shows it.
func Secret() string {
	raw := make([]byte, 20)
	rand.Read(raw)
	return encoding.EncodeToString(raw)
}

// At is the code of a secret at a Unix time, or empty when the secret is not
// valid.
func At(secret string, unix int64) string {
	key, err := encoding.DecodeString(strings.ToUpper(strings.TrimRight(strings.Join(strings.Fields(secret), ""), "=")))
	if err != nil || len(key) == 0 {
		return ""
	}
	mac := hmac.New(sha1.New, key)
	binary.Write(mac, binary.BigEndian, uint64(unix/step))
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[at:])&0x7fffffff%1_000_000)
}

// Verify returns the step a code belongs to: the current one, the one before,
// or the one after, since clocks drift.
func Verify(secret, code string, unix int64) (int64, bool) {
	code = strings.TrimSpace(code)
	found, ok := int64(0), false
	for _, drift := range []int64{-1, 0, 1} {
		want := At(secret, unix+drift*step)
		if len(want) == 6 && subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && !ok {
			found, ok = unix/step+drift, true
		}
	}
	return found, ok
}

// URI is what the QR code holds.
func URI(issuer, account, secret string) string {
	escape := func(text string) string { return strings.ReplaceAll(url.QueryEscape(text), "+", "%20") }
	return fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s&algorithm=SHA1&digits=6&period=%d",
		escape(issuer), escape(account), secret, escape(issuer), step)
}

// QR is a data URI with the QR code of text, as an SVG.
func QR(text string) string {
	code, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return ""
	}
	bitmap := code.Bitmap() // with the quiet zone
	size := len(bitmap)
	var path strings.Builder
	for y, row := range bitmap {
		for x, dark := range row {
			if dark {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", x, y)
			}
		}
	}
	pixels := size * max(1, (200+size-1)/size)
	svg := fmt.Sprintf(`<?xml version="1.0" standalone="yes"?><svg xmlns="http://www.w3.org/2000/svg" version="1.1" width="%d" height="%d" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="%s"/></svg>`,
		pixels, pixels, size, size, size, size, path.String())
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}

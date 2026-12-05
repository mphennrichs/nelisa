package domain

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"time"
)

// TOTP da RFC 6238 com os parâmetros que todo app autenticador aceita.
const (
	TOTPSecretBytes = 20
	TOTPDigits      = 6
	TOTPPeriod      = 30 * time.Second
	// totpSkew aceita o passo anterior e o seguinte: relógio do celular
	// um pouco fora, ou o código digitado na virada.
	totpSkew = 1
)

// TOTPStep é o passo de tempo de now.
func TOTPStep(now time.Time) int64 { return now.Unix() / int64(TOTPPeriod/time.Second) }

// TOTPCode é o código de secret no passo step (RFC 4226, truncagem dinâmica).
func TOTPCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000)
}

// MatchTOTP diz em que passo code vale para secret perto de now. Não sabe de
// reuso: quem chama recusa passo que não seja posterior ao último aceito.
func MatchTOTP(secret []byte, code string, now time.Time) (step int64, ok bool) {
	if len(code) != TOTPDigits {
		return 0, false
	}
	cur := TOTPStep(now)
	for s := cur - totpSkew; s <= cur+totpSkew; s++ {
		if subtle.ConstantTimeCompare([]byte(TOTPCode(secret, s)), []byte(code)) == 1 {
			return s, true
		}
	}
	return 0, false
}

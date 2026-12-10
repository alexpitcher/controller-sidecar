package nokia

import (
	"crypto/sha256"
	"errors"
	"strings"
)

// sha256Crypt is the "$5$" password hash of crypt(3) (Ulrich Drepper,
// "Unix crypt using SHA-256 and SHA-512", the public-domain specification),
// with the default 5000 rounds. The web application of some operator builds
// sends this hash of the password, salted with a value from the login
// challenge, instead of the password itself (docs/32 step 3, Form B).
//
// salt is the salt string alone or in the "$5$salt" form; a "rounds="
// parameter is refused, because no source shows the device sending one.
func sha256Crypt(password, salt string) (string, error) {
	salt = strings.TrimPrefix(salt, "$5$")
	if strings.HasPrefix(salt, "rounds=") {
		return "", errors.New("a salt with a rounds parameter is not supported")
	}
	if i := strings.IndexByte(salt, '$'); i >= 0 {
		salt = salt[:i]
	}
	if len(salt) > 16 {
		salt = salt[:16]
	}
	if salt == "" {
		return "", errors.New("empty salt")
	}
	key, s := []byte(password), []byte(salt)

	h := sha256.New()
	h.Write(key)
	h.Write(s)
	h.Write(key)
	b := h.Sum(nil)

	h.Reset()
	h.Write(key)
	h.Write(s)
	for n := len(key); n > 0; n -= 32 {
		if n > 32 {
			h.Write(b)
		} else {
			h.Write(b[:n])
		}
	}
	for n := len(key); n > 0; n >>= 1 {
		if n&1 != 0 {
			h.Write(b)
		} else {
			h.Write(key)
		}
	}
	a := h.Sum(nil)

	h.Reset()
	for range key {
		h.Write(key)
	}
	p := repeatTo(h.Sum(nil), len(key))

	h.Reset()
	for i := 0; i < 16+int(a[0]); i++ {
		h.Write(s)
	}
	sq := repeatTo(h.Sum(nil), len(s))

	for i := 0; i < 5000; i++ {
		h.Reset()
		if i&1 != 0 {
			h.Write(p)
		} else {
			h.Write(a)
		}
		if i%3 != 0 {
			h.Write(sq)
		}
		if i%7 != 0 {
			h.Write(p)
		}
		if i&1 != 0 {
			h.Write(a)
		} else {
			h.Write(p)
		}
		a = h.Sum(nil)
	}

	const alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var out strings.Builder
	out.WriteString("$5$" + salt + "$")
	emit := func(b2, b1, b0 byte, n int) {
		w := uint(b2)<<16 | uint(b1)<<8 | uint(b0)
		for ; n > 0; n-- {
			out.WriteByte(alphabet[w&0x3f])
			w >>= 6
		}
	}
	for _, g := range [][3]int{{0, 10, 20}, {21, 1, 11}, {12, 22, 2}, {3, 13, 23}, {24, 4, 14}, {15, 25, 5}, {6, 16, 26}, {27, 7, 17}, {18, 28, 8}, {9, 19, 29}} {
		emit(a[g[0]], a[g[1]], a[g[2]], 4)
	}
	emit(0, a[31], a[30], 3)
	return out.String(), nil
}

// repeatTo returns n bytes made of digest repeated.
func repeatTo(digest []byte, n int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		out = append(out, digest...)
	}
	return out[:n]
}

package transaction

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

// X's own signer (public module, 30 December 2026) produced this value in a
// browser for a random key and frame row. The row's red channel resolves to
// 103.503, so an imprecise easing solver rounds it down and signs differently.
func TestHeaderMatchesBrowserSigner(t *testing.T) {
	const browser = "jlWP1fzFtztwqTzg/KsF1IkJB62Y6pZeNwaLKJtmHidcB0JWLFhKw0hLX8eM9AxP9bpta4g+gTG5I00y5ID4sJemppeQjQ"
	want := unmask(t, browser)
	key := base64.StdEncoding.EncodeToString(want[:48])
	document := `<meta name="twitter-site-verification" content="` + key + `"/>`
	rows := strings.Repeat(" C 74 105, 51 238, 48 103 h 46 s 25 212, 114 131", 16)
	for i := range 4 {
		document += fmt.Sprintf(`<svg id="loading-x-anim-%d"><g><path d="M12 0"></path><path d="M 10,30%s"></path></g></svg>`, i, rows)
	}
	const signer = "[P,F]=[N[B(i.g,`x`)](e[25],16),N[K(i.W,`y`)](N[W(i.Q,`z`)](N[B(i.o,`x`)](e[35],16),N[K(i.X,`y`)](e[42],16)),N[H(i.x0,`z`)](e[14],16))]"
	generator, err := New(document, signer)
	if err != nil {
		t.Fatal(err)
	}
	header, err := generator.Header("POST", "/graphql/synthetic4/CreateTweet", time.UnixMilli(1798653604000))
	if err != nil {
		t.Fatal(err)
	}
	if got := unmask(t, header); !bytes.Equal(got, want) {
		t.Fatalf("signature = %x, browser signs %x", got, want)
	}
}

// Each value is XORed with its random first byte.
func unmask(t *testing.T, header string) []byte {
	t.Helper()
	wire, err := base64.RawStdEncoding.DecodeString(header)
	if err != nil {
		t.Fatal(err)
	}
	for i := range wire[1:] {
		wire[i+1] ^= wire[0]
	}
	return wire[1:]
}

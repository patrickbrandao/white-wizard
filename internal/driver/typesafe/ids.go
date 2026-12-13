package typesafe

import (
	"encoding/hex"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/driver/ids"
	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// requestIDLen is "req_" and the 32 hex digits of a UUID.
const requestIDLen = 4 + 32

// uuid7 is "req_" and a UUID version 7 without dashes: 48 bits of Unix
// milliseconds, the version, 12 random bits, the variant and 62 random bits
// (observed: req_01a26cab8528774887aa9eddf3056f92, whose first 12 digits
// are the time of the answer's Date header).
func uuid7(now time.Time, rng *generate.RNG) string {
	var b [16]byte
	ms := uint64(now.UnixMilli()) //nolint:gosec // G115: milliseconds since 1970 are positive
	for i := range 6 {
		b[i] = byte(ms >> (8 * (5 - i))) //nolint:gosec // G115: one byte of the timestamp
	}
	r1, r2 := rng.Uint64(), rng.Uint64()
	b[6] = 0x70 | byte(r1&0x0f) //nolint:gosec // G115: masked to a nibble
	b[7] = byte(r1 >> 8)        //nolint:gosec // G115: one byte of the draw
	b[8] = 0x80 | byte(r2&0x3f) //nolint:gosec // G115: masked to 6 bits
	for i := 9; i < 16; i++ {
		b[i] = byte(r2 >> (8 * (i - 8))) //nolint:gosec // G115: one byte of the draw
	}
	return "req_" + hex.EncodeToString(b[:])
}

// RequestID shapes the request id from the engine's unique token.
func (d *Driver) RequestID(_ driver.Kind, unique string) string {
	return uuid7(time.Now(), ids.FromToken(unique))
}

// ResponseID: the response has no id of its own; the engine gets the same
// form as the request id.
func (d *Driver) ResponseID(_ driver.Kind, rng *generate.RNG, now time.Time) string {
	return uuid7(now, rng)
}

// ToolCallID: the API has no tool calls.
func (d *Driver) ToolCallID(driver.Kind, *generate.RNG) string { return "" }

// requestIDOf is the id of req, or a new one for an answer the engine gave
// no id to (errors before the body is parsed, the models listing).
func requestIDOf(req *core.Request) string {
	if req != nil && len(req.RequestID) == requestIDLen && strings.HasPrefix(req.RequestID, "req_") {
		return req.RequestID
	}
	return uuid7(time.Now(), ids.FromToken(strconv.FormatUint(rand.Uint64(), 36)))
}

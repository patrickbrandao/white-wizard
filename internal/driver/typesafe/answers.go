package typesafe

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// The answers are invented, and the same request always gets the same
// answers: every draw comes from a hash of the model, the state and the
// question (name and text). What the real API computes from the
// probabilities is computed the same way (documented, "How confidence is
// calculated"): choice is the most likely option, score the
// probability-weighted level, confidence the documented formula of each
// type. Probabilities come with two decimals and add up to 1, as in every
// documented example.

// rnd is a splitmix64 stream seeded by a FNV-64a hash.
type rnd struct{ s uint64 }

func newRnd(parts ...[]byte) *rnd {
	h := uint64(14695981039346656037)
	for _, p := range parts {
		for _, c := range p {
			h ^= uint64(c)
			h *= 1099511628211
		}
		h *= 1099511628211
	}
	return &rnd{s: h}
}

// float is the next draw in [0, 1).
func (r *rnd) float() float64 {
	r.s += 0x9E3779B97F4A7C15
	z := r.s
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	z ^= z >> 31
	return float64(z>>11) / (1 << 53)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// fnum writes v with two decimals at most, the way Python's json writes a
// float: always with a decimal point (0.0, 1.0, 0.56).
func fnum(v float64) string {
	v = round2(v)
	if v == 0 {
		v = 0 // no negative zero
	}
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// roundTo100 rounds a distribution to two decimals that add up to exactly
// 1 (largest remainder); the returned values are hundredths.
func roundTo100(p []float64) []int {
	out := make([]int, len(p))
	rem := make([]float64, len(p))
	sum := 0
	for i, v := range p {
		f := math.Floor(v * 100)
		out[i], rem[i] = int(f), v*100-f
		sum += out[i]
	}
	for ; sum < 100; sum++ {
		best := 0
		for i := range rem {
			if rem[i] > rem[best] {
				best = i
			}
		}
		out[best]++
		rem[best] = -1
	}
	return out
}

func normalize(w []float64) []float64 {
	total := 0.0
	for _, v := range w {
		total += v
	}
	for i := range w {
		w[i] /= total
	}
	return w
}

func argmax(p []float64) int {
	best := 0
	for i := range p {
		if p[i] > p[best] {
			best = i
		}
	}
	return best
}

// noulValue draws the probability of yes: most answers are clear, some
// sit in the unsettled middle.
func noulValue(r *rnd) float64 {
	side, u := r.float(), r.float()
	switch {
	case side < 0.45:
		return 0.5 * u * u * u
	case side < 0.9:
		return 1 - 0.5*u*u*u
	}
	return 0.3 + 0.4*u
}

// choiceDist draws the probabilities of n options: one clear winner most
// of the time. peak >= 0 puts the winner there.
func choiceDist(r *rnd, n, peak int) []float64 {
	w := make([]float64, n)
	for i := range w {
		w[i] = math.Exp(8 * r.float())
	}
	if peak >= 0 && peak < n {
		w[peak] = math.Exp(8) * (4 + 16*r.float())
	}
	return normalize(w)
}

// choiceConfidence is (p_max - 1/n) / (1 - 1/n); 1 with a single option.
func choiceConfidence(p []float64) float64 {
	n := float64(len(p))
	if n < 2 {
		return 1
	}
	return (p[argmax(p)] - 1/n) / (1 - 1/n)
}

// scoreDist draws the probabilities of n ordered levels around a centre;
// centre < 0 draws it.
func scoreDist(r *rnd, n int, centre float64) []float64 {
	c, sigma := r.float()*float64(n-1), 0.3+0.9*r.float()
	if centre >= 0 {
		c, sigma = math.Min(centre, float64(n-1)), 0.35
	}
	w := make([]float64, n)
	for i := range w {
		d := float64(i) - c
		w[i] = math.Exp(-d * d / (2 * sigma * sigma))
	}
	return normalize(w)
}

// scoreConfidence is max(0, 1 - sum(p_i |i - m|) / MAD_unif), where m is
// the most likely level and MAD_unif the mean distance of an even spread
// from the middle level; 1 with a single level.
func scoreConfidence(p []float64) float64 {
	n := len(p)
	if n < 2 {
		return 1
	}
	m := argmax(p)
	dist, mad := 0.0, 0.0
	for i, v := range p {
		dist += v * math.Abs(float64(i-m))
		mad += math.Abs(float64(i) - float64(n-1)/2)
	}
	mad /= float64(n)
	return math.Max(0, 1-dist/mad)
}

// fromHundredths turns rounded hundredths back into probabilities, so
// that choice, score and confidence follow from the probabilities the
// client sees.
func fromHundredths(h []int) []float64 {
	p := make([]float64, len(h))
	for i, v := range h {
		p[i] = float64(v) / 100
	}
	return p
}

// number reads a JSON number.
func jsonNumber(raw []byte) (float64, bool) {
	if kindOf(raw) != '0' {
		return 0, false
	}
	v, err := strconv.ParseFloat(string(bytes.TrimSpace(raw)), 64)
	return v, err == nil
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// answer writes the answer of q. script is the value a scenario gave for
// the question (nil = none; see render).
func answer(q question, seed [][]byte, script json.RawMessage) string {
	r := newRnd(append(seed, []byte(q.name), q.raw)...)
	if kindOf(script) == 'o' {
		if _, ok := field(entries(script), "type"); ok {
			return string(script) // a whole answer, as given
		}
	}
	switch q.typ {
	case typeChoice:
		peak := -1
		if kindOf(script) == 's' {
			for i, o := range q.options {
				if o == text(script) {
					peak = i
				}
			}
		}
		h := roundTo100(choiceDist(r, len(q.options), peak))
		p := fromHundredths(h)
		var b strings.Builder
		b.WriteString(`{"type":"choice","choice":` + quote(q.options[argmax(p)]) + `,"confidence":` + fnum(choiceConfidence(p)) + `,"probabilities":{`)
		for i, o := range q.options {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(quote(o) + ":" + fnum(p[i]))
		}
		b.WriteString("}}")
		return b.String()
	case typeScore:
		centre := -1.0
		if v, ok := jsonNumber(script); ok {
			centre = math.Max(0, v)
		}
		p := fromHundredths(roundTo100(scoreDist(r, len(q.levels), centre)))
		score := 0.0
		for i, v := range p {
			score += float64(i) * v
		}
		var legend, probs strings.Builder
		for i, l := range q.levels {
			if i > 0 {
				legend.WriteByte(',')
				probs.WriteByte(',')
			}
			k := quote(strconv.Itoa(i))
			legend.WriteString(k + ":" + compact(l))
			probs.WriteString(k + ":" + fnum(p[i]))
		}
		return `{"type":"score","score":` + fnum(score) + `,"confidence":` + fnum(scoreConfidence(p)) +
			`,"legend":{` + legend.String() + `},"probabilities":{` + probs.String() + `}}`
	case typeBox:
		top, left := 0.6*r.float(), 0.6*r.float()
		bottom, right := top+0.1+0.3*r.float(), left+0.1+0.3*r.float()
		conf := 0.5 + 0.5*r.float()
		if kindOf(script) == 'o' {
			es := entries(script)
			for k, dst := range map[string]*float64{"top": &top, "bottom": &bottom, "left": &left, "right": &right, "confidence": &conf} {
				if raw, ok := field(es, k); ok {
					if v, ok := jsonNumber(raw); ok {
						*dst = clamp01(v)
					}
				}
			}
		}
		return `{"type":"box","box":{"top":` + fnum(top) + `,"bottom":` + fnum(bottom) + `,"left":` + fnum(left) + `,"right":` + fnum(right) +
			`},"confidence":` + fnum(conf) + `}`
	}
	v := noulValue(r)
	if s, ok := jsonNumber(script); ok {
		v = clamp01(s)
	}
	return `{"type":"noul","noul":` + fnum(v) + `}`
}

// compact is raw without insignificant whitespace.
func compact(raw []byte) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// outputTokens is usage.output_tokens of the questions. The real count is
// not documented (the examples go from 12 to 21 for one Noul or Score and
// 39 for one three-option Choice); this is a fixed cost per question and
// per option, not conferred.
func outputTokens(qs []question) int {
	n := 0
	for _, q := range qs {
		switch q.typ {
		case typeChoice:
			n += 12 + 9*len(q.options)
		case typeScore:
			n += 18
		case typeBox:
			n += 21
		default:
			n += 16
		}
	}
	return n
}

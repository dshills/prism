package providers

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
)

// outputCap remembers, for one provider, the most output tokens its model
// takes. Prism asks for a generous limit (and twice that when a response is
// cut off), which some models refuse outright: Anthropic answers "max_tokens:
// 65536 > 64000, which is the maximum allowed", OpenAI "supports at most
// 32768 completion tokens". The cap in the refusal is learned and used for
// that request and every later one, so a model with a lower ceiling reviews
// at its ceiling instead of failing.
type outputCap struct {
	max atomic.Int64 // 0: none learned
}

// limit is maxTokens within the learned cap.
func (c *outputCap) limit(maxTokens int) int {
	if m := int(c.max.Load()); m > 0 && maxTokens > m {
		return m
	}
	return maxTokens
}

// sendCapped sends req with its MaxTokens within the cap, and when the
// model refuses that limit and names its own, learns it and sends again at
// it, at most twice (a refusal can name an exclusive bound).
func sendCapped(req ReviewRequest, c *outputCap, send func(ReviewRequest) (ReviewResponse, error)) (ReviewResponse, error) {
	req.MaxTokens = c.limit(req.MaxTokens)
	resp, err := send(req)
	for range 2 {
		capTokens, ok := refusedOutputLimit(err, req.MaxTokens)
		if !ok {
			break
		}
		c.max.Store(int64(capTokens))
		req.MaxTokens = capTokens
		resp, err = send(req)
	}
	return resp, err
}

// outputLimitFields are the request fields an output-limit refusal names:
// OpenAI's two, Anthropic's, Gemini's (in either case).
var outputLimitFields = []string{"max_tokens", "max_completion_tokens", "max_output_tokens", "maxoutputtokens"}

// minOutputCap is the smallest number taken as an output cap. Smaller numbers
// in a refusal are model names, versions and tags.
const minOutputCap = 256

var (
	limitNumber = regexp.MustCompile(`\d[\d,]*`)
	// limitRange is "[1, 8193)": its upper bound is exclusive.
	limitRange = regexp.MustCompile(`\[\s*\d[\d,]*\s*,\s*(\d[\d,]*)\s*\)`)
)

// limitCues are what comes immediately before a cap in a refusal: "supports
// at most 32768", "65536 > 64000", "limited to 8192". A cue must end right
// at the number, so "maximum context length 128000" or "rate limit 1000" do
// not cue theirs. The list keeps to how providers word a cap; looser words ("limit is",
// "allowed") also come before rate limits and input sizes.
var limitCues = []string{"at most", "up to", "maximum", "maximum of", "maximum is",
	"limit of", "limited to", "cap", "cap of", "capped at", ">", "<"} // "<" is also "<=", whose '=' hasCue trims

// rateBefore, as a whole word in the clause before a number, and
// rateUnits, as the words right after it, mark the number as a rate or
// request limit, never an output cap, whatever cues it: "rate limit of
// 1000", "1000 requests", "1000 tokens per minute". Whole words, so
// "requested" or "generated" do not count, and "requests" before a number
// says nothing about the number itself.
var (
	rateBefore = regexp.MustCompile(`\brate\b`)
	rateUnits  = regexp.MustCompile(`^\s*(tokens?\s*)?(requests\b|rpm\b|rps\b|rpd\b|tpm\b|(per|/)\s*(\d+)?\s*(min|minutes?|s|secs?|seconds?|hours?|days?)\b)`)
	// contextBefore marks a clause talking about prompt/input/context-window
	// sizes rather than an output cap, preventing uncued input token counts
	// from being mistaken for a model's output-token ceiling.
	contextBefore = regexp.MustCompile(`\b(context\s+(length|window)|prompt\s+(is|has|tokens?|length)|input\s+tokens?|in\s+the\s+messages)\b`)
	// newSubject before an output-limit field in a rate's clause means the
	// field starts a statement of its own: "... and max_tokens cap 4096".
	newSubject = regexp.MustCompile(`\b(and|but|while|whereas)\b`)
)

// cueWindow is how far before a number its cue may start.
const cueWindow = 24

// compareWindow is how far before a number the other side of a comparison
// with it is read: room for "max_completion_tokens:" with a number and "<=".
const compareWindow = 64

// refusedOutputLimit reports whether err is the model refusing requested as
// its output limit, and the most it takes: the largest number in the refusal
// below requested that follows a cue ("at most 32768", "> 64000") or ends a
// half-open range ("[1, 8193)", taken as 8192). Only when no number is cued
// does the largest one stand, since a refusal can also quote input sizes or
// a context window. Numbers under 256 are model names and versions, not
// limits; no model with a smaller cap could answer a review anyway.
func refusedOutputLimit(err error, requested int) (int, bool) {
	var re *requestError
	if !errors.As(err, &re) || (re.status != 400 && re.status != 422) || requested <= 0 {
		return 0, false
	}
	lower := strings.ToLower(re.body)
	if !hasOutputField(lower) {
		return 0, false
	}
	exclusive := map[int]bool{} // start offsets of half-open ranges' ends
	for _, m := range limitRange.FindAllStringSubmatchIndex(re.body, -1) {
		exclusive[m[2]] = true
	}
	cued, largest := 0, 0
	clause, prevEnd := 0, 0 // where the current number's clause starts; the last number's end
	skip := map[int]bool{}  // start offsets of numbers that belong to a rate
	for _, m := range limitNumber.FindAllStringIndex(re.body, -1) {
		for m[1] > m[0] && re.body[m[1]-1] == ',' {
			m[1]-- // "4096, then" ends a clause at the comma, not inside the number
		}
		if i := strings.LastIndexAny(re.body[prevEnd:m[0]], ";,."); i >= 0 {
			clause = prevEnd + i + 1
		}
		prevEnd = m[1]
		n, err := strconv.Atoi(strings.ReplaceAll(re.body[m[0]:m[1]], ",", ""))
		if err != nil || skip[m[0]] {
			continue
		}
		// Offsets are into body: lowercasing can change byte lengths, so
		// only the text around the number is lowercased. The rate check
		// reads the number's whole clause; the cue must sit right before
		// the number.
		before := strings.ToLower(re.body[max(0, m[0]-cueWindow):m[0]])
		after := strings.ToLower(re.body[m[1]:min(len(re.body), m[1]+cueWindow)])
		if isRate(strings.ToLower(re.body[clause:m[0]]), after) {
			// A rate's interval ("per 3600 seconds") is part of the rate.
			if u := rateUnits.FindStringSubmatchIndex(after); u != nil && u[8] >= 0 {
				skip[m[1]+u[8]] = true
			}
			continue
		}
		clauseLower := strings.ToLower(re.body[clause:m[0]])
		if contextBefore.MatchString(clauseLower) && !hasOutputField(clauseLower) {
			continue
		}
		// In "4096 < 8192" the number right of "<" is only compared with.
		// The left side may be a field's value, so its window holds the
		// longest field name as well.
		left := strings.ToLower(re.body[max(0, m[0]-compareWindow):m[0]])
		if comparedLess(left, requested) {
			continue
		}
		isCued := exclusive[m[0]] || hasCue(before)
		// The end of a half-open range, or a strict "< n", is one past the
		// most the model takes.
		if exclusive[m[0]] || strictLess(left, requested) {
			n--
		}
		if n < minOutputCap || n >= requested {
			continue
		}
		largest = max(largest, n)
		if isCued {
			cued = max(cued, n)
		}
	}
	best := cmp.Or(cued, largest)
	return best, best > 0
}

// lessLeft reports whether the text before a number ends in "<" or "<=",
// and if so, the number standing on the other side of it, if any.
func lessLeft(before string) (less bool, left int, numeric bool) {
	before = strings.TrimRight(before, " \t\r\n:=")
	if !strings.HasSuffix(before, "<") {
		return false, 0, false
	}
	left, numeric = trailingNumber(strings.TrimRight(strings.TrimSuffix(before, "<"), " \t\r\n"))
	return true, left, numeric
}

// trailingNumber returns the standalone number s ends in: digits (with
// thousands commas or a decimal part, whose integer part it returns) that
// are not the tail of a word, so "4096" and "4096.0" are numbers, while the
// "4" of "gpt-4", "v4" or "llama:4" and the "1" of "gpt-4.1" are not. After
// a colon, the digits are a field's value only after an output-limit field
// or "limit" ("max_tokens:4096", "limit:4096").
func trailingNumber(s string) (int, bool) {
	head := strings.TrimRight(s, "0123456789,")
	digits := strings.ReplaceAll(s[len(head):], ",", "")
	if digits == "" {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false
	}
	if head == "" {
		return n, true
	}
	c := head[len(head)-1]
	if c == '.' && len(head) > 1 && head[len(head)-2] >= '0' && head[len(head)-2] <= '9' {
		return trailingNumber(head[:len(head)-1]) // the integer part of a decimal
	}
	if c == ':' && len(head) > 1 && isWordByte(head[len(head)-2]) {
		return n, colonValue(head[:len(head)-1])
	}
	return n, !isWordByte(c) && c != '-' && c != '.' && c != '/'
}

// colonValue reports whether a number joined by a colon to name is the
// value of a field named name, an output limit or "limit", rather than a
// model's tag: "llama:3", or "mistral-large:2407", which is not small.
func colonValue(name string) bool {
	start := len(name)
	for start > 0 && isWordByte(name[start-1]) {
		start--
	}
	field := name[start:]
	return strings.EqualFold(field, "limit") || slices.ContainsFunc(outputLimitFields, func(f string) bool {
		return strings.EqualFold(field, f)
	})
}

func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// strictLess reports whether the text before a number ends in "<" but not
// "<=", as a bound the number itself does not meet: after a word, "max_tokens
// must be < 8192", or after the amount requested, "max_tokens: 65536 < 8192".
func strictLess(before string, requested int) bool {
	less, left, numeric := lessLeft(before)
	return less && (!numeric || left == requested) && !strings.HasSuffix(strings.TrimRight(before, " \t\r\n:"), "<=")
}

// comparedLess reports whether the number is the right side of a
// comparison with a number other than the amount requested, "4096 < 65536":
// the larger side, usually the amount requested, and never the cap; a
// comparison of something else, "input tokens: 131072 < 32768", is not about
// the cap either. Compared with the request itself, "65536 < 8192", the
// right side is the bound.
func comparedLess(before string, requested int) bool {
	less, left, numeric := lessLeft(before)
	return less && numeric && left != requested
}

func hasOutputField(lower string) bool {
	return slices.ContainsFunc(outputLimitFields, func(f string) bool {
		return strings.Contains(lower, f)
	})
}

// isRate reports whether the text around a number marks it as a rate or
// request limit: "rate" in the number's clause, unless an output-limit field
// starts a statement of its own after it ("rate limit of 1000 requests and
// max_tokens cap 4096" leaves the 4096 a cap, while "rate limit for
// max_tokens is at most 10000" is still a rate), or a rate unit right after
// the number.
func isRate(clause, after string) bool {
	if all := rateBefore.FindAllStringIndex(clause, -1); len(all) > 0 {
		rest := clause[all[len(all)-1][1]:]
		starts := slices.ContainsFunc(outputLimitFields, func(f string) bool {
			i := strings.Index(rest, f)
			return i >= 0 && newSubject.MatchString(rest[:i])
		})
		if !starts {
			return true
		}
	}
	return rateUnits.MatchString(after)
}

// hasCue reports whether the text just before a number ends in one of
// limitCues, ignoring the whitespace and ':' or '=' between them.
func hasCue(before string) bool {
	before = strings.TrimRight(before, " \t\r\n:=")
	for _, c := range limitCues {
		if strings.HasSuffix(before, c) {
			return true
		}
	}
	return false
}

package providers

import (
	"cmp"
	"errors"
	"regexp"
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
	rateUnits  = regexp.MustCompile(`^\s*(tokens?\s*)?(requests\b|rpm\b|rps\b|rpd\b|tpm\b|per (minute|second|hour|day)\b|/\s*(min|minute|s|sec|second|hour|day)\b)`)
)

// cueWindow is how far before a number its cue may start.
const cueWindow = 24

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
	named := false
	for _, f := range outputLimitFields {
		if strings.Contains(lower, f) {
			named = true
			break
		}
	}
	if !named {
		return 0, false
	}
	exclusive := map[int]bool{} // start offsets of half-open ranges' ends
	for _, m := range limitRange.FindAllStringSubmatchIndex(re.body, -1) {
		exclusive[m[2]] = true
	}
	cued, largest := 0, 0
	for _, m := range limitNumber.FindAllStringIndex(re.body, -1) {
		n, err := strconv.Atoi(strings.ReplaceAll(re.body[m[0]:m[1]], ",", ""))
		if err != nil {
			continue
		}
		// Offsets are into body: lowercasing can change byte lengths, so
		// only the windows around the number are lowercased.
		before := strings.ToLower(re.body[max(0, m[0]-cueWindow):m[0]])
		after := strings.ToLower(re.body[m[1]:min(len(re.body), m[1]+cueWindow)])
		// The rate check reads the number's whole clause, however long; the
		// cue must sit right before the number.
		if isRate(strings.ToLower(re.body[:m[0]]), after) {
			continue
		}
		isCued := exclusive[m[0]] || hasCue(before)
		// The end of a half-open range, or a strict "< n", is one past the
		// most the model takes.
		if exclusive[m[0]] || strictLess(before) {
			n--
		}
		if n < 256 || n >= requested {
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

// strictLess reports whether the text before a number ends in "<" but not
// "<=": a strict bound, which the number itself does not meet.
func strictLess(before string) bool {
	return strings.HasSuffix(strings.TrimRight(before, " \t\r\n:"), "<")
}

// isRate reports whether the text around a number marks it as a rate or
// request limit: the clause before it, or the words right after it.
func isRate(before, after string) bool {
	if i := strings.LastIndexAny(before, ";,."); i >= 0 {
		before = before[i+1:]
	}
	return rateBefore.MatchString(before) || rateUnits.MatchString(after)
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

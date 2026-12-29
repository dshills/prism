package review

import (
	"context"
	"fmt"

	"github.com/dshills/prism/internal/cache"
	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/providers"
)

// question is one thing asked of a model besides the review itself: the
// second opinion on a finding, or the check against what was asked for.
type question struct {
	// kind names the question and its version. It is part of the cached
	// answer's key: a change to the prompt or the parsing of its answer must
	// not replay answers given to the old one.
	kind         string
	system, user string
	maxTokens    int
	output       *providers.Output
	// prefix is the start of user that other questions share, for the
	// provider's prompt cache.
	prefix string
}

// answer is what came of a question. ok is false when it was not answered
// usably; calls and resp then still say what the attempt cost, and err why.
type answer struct {
	content string
	ok      bool
	err     error
	calls   int
	resp    providers.ReviewResponse
}

// asker puts questions to one model. Usable answers are cached. It takes its
// turn with the reviews it runs beside (Throttle), and is safe for
// concurrent use.
type asker struct {
	who    Reviewer
	model  providers.Reviewer
	effort string
	cache  *cache.Cache
	sem    chan struct{} // calls at once
}

func newAsker(who Reviewer, model providers.Reviewer, cfg config.Config, concurrency int) *asker {
	rc, err := cache.New(cfg.CacheEnabled(), cfg.Cache.Dir, cfg.Cache.TTLSeconds)
	if err != nil {
		rc, _ = cache.New(false, "", 0) // as in a review, no cache is not fatal
	}
	return &asker{who: who, model: model, effort: cfg.ReasoningEffort, cache: rc, sem: make(chan struct{}, concurrency)}
}

// ask puts q to the model. usable says whether an answer is one that can be
// read; another is not cached.
func (a *asker) ask(ctx context.Context, q question, usable func(content string) error) answer {
	key := cache.BuildCacheKey(a.who.Provider, a.who.Model,
		fmt.Sprintf("%s,effort=%s\n%s\x00%s", q.kind, a.effort, q.system, q.user))
	if cached, hit := a.cache.Get(key); hit && usable(cached) == nil {
		return answer{content: cached, ok: true}
	}
	// Only a cache miss takes a slot.
	select {
	case a.sem <- struct{}{}:
		defer func() { <-a.sem }()
	case <-ctx.Done():
		return answer{err: ctx.Err()}
	}
	if shared := throttleFrom(ctx); shared != nil {
		if !shared.acquire(ctx) {
			return answer{err: ctx.Err()}
		}
		defer shared.release()
		if shared.limiter != nil {
			if err := shared.limiter.Wait(ctx); err != nil {
				return answer{err: err}
			}
		}
	}
	resp, err := a.model.Review(ctx, providers.ReviewRequest{
		SystemPrompt: q.system,
		UserPrompt:   q.user,
		MaxTokens:    q.maxTokens,
		Effort:       a.effort,
		Output:       q.output,
		CacheKey:     promptCacheKey(q.system + "\x00" + q.prefix),
	})
	out := answer{content: resp.Content, err: err, calls: providers.CallsOf(resp), resp: resp}
	if err == nil {
		out.err = usable(resp.Content)
	}
	if out.ok = out.err == nil; out.ok {
		_ = a.cache.Put(key, resp.Content)
	}
	return out
}

// charge adds the calls and tokens of answers to cov.
func (c *Coverage) charge(cfg config.Config, answers ...answer) {
	var usage usageLedger
	for _, a := range answers {
		c.LLMCalls += a.calls
		usage.add(a.resp.Provider, a.resp.Model, a.resp.Usage)
	}
	tokens := usage.list()
	priceTokens(tokens, cfg.Prices)
	c.Tokens = mergeTokens(c.Tokens, tokens)
}

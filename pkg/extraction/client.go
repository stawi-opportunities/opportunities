package extraction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stawi-opportunities/opportunities/pkg/backoff"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

// Production provider defaults. Deploy selects via INFERENCE_PROVIDER /
// EMBEDDING_PROVIDER (nvidia | google | custom) or sets BASE_URL explicitly.
const (
	// NVIDIABuildBaseURL is the OpenAI-compatible root for hosted NIM.
	NVIDIABuildBaseURL = "https://integrate.api.nvidia.com"
	// NVIDIABuildChatModel is the default instruct model for extraction,
	// recipe generation, CV parse, and how_to_apply peel.
	NVIDIABuildChatModel = "meta/llama-3.1-8b-instruct"
	// NVIDIABuildEmbedModel is the default embedding model: multilingual +
	// cross-lingual QA retrieval (26 languages). Native width is 2048; pin
	// EMBEDDING_DIMENSIONS=1024 (Matryoshka) to match opportunities.embedding
	// vector(1024). Replaces English-only nv-embedqa-e5-v5.
	NVIDIABuildEmbedModel = "nvidia/llama-nemotron-embed-1b-v2"

	// GoogleAIBaseURL is Gemini via Google's OpenAI-compatible surface
	// (https://ai.google.dev/gemini-api/docs/openai).
	GoogleAIBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	// GoogleAIChatModel is a fast default for peel/recipes/CV chat.
	GoogleAIChatModel = "gemini-2.0-flash"
	// GoogleAIEmbedModel is the OpenAI-compat embedding id (native 768-d;
	// set EMBEDDING_DIMENSIONS only if the product column matches).
	GoogleAIEmbedModel = "text-embedding-004"
)

// Provider names for INFERENCE_PROVIDER / EMBEDDING_PROVIDER.
const (
	ProviderNVIDIA = "nvidia"
	ProviderGoogle = "google"
	ProviderCustom = "custom"
)

// ResolveInference returns the configured chat-completion backend.
// Empty baseURL means "AI extraction disabled" unless provider presets apply.
//
// provider is nvidia | google | custom | "" (alias of custom when URL set).
// When provider is nvidia/google and baseURL is empty, defaults are filled.
// Key is still required for a usable backend (except local/custom without auth).
func ResolveInference(provider, inferenceURL, inferenceModel, inferenceKey string) (string, string, string) {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case ProviderNVIDIA, "nim", "build.nvidia":
		if inferenceURL == "" {
			inferenceURL = NVIDIABuildBaseURL
		}
		if inferenceModel == "" {
			inferenceModel = NVIDIABuildChatModel
		}
	case ProviderGoogle, "gemini", "google-ai":
		if inferenceURL == "" {
			inferenceURL = GoogleAIBaseURL
		}
		if inferenceModel == "" {
			inferenceModel = GoogleAIChatModel
		}
	case "", ProviderCustom:
		// explicit URL/model only
	default:
		// unknown provider: treat as custom (use URL as-is)
	}
	return inferenceURL, inferenceModel, inferenceKey
}

// ResolveInferenceOrNVIDIA returns the configured chat backend, falling
// back to NVIDIA Build URL/model when baseURL or model are empty but a
// key is present (CLI tools: how-to-apply-backfill, recipe-gen).
func ResolveInferenceOrNVIDIA(inferenceURL, inferenceModel, inferenceKey string) (string, string, string) {
	if inferenceKey == "" && inferenceURL == "" {
		return "", "", ""
	}
	return ResolveInference(ProviderNVIDIA, inferenceURL, inferenceModel, inferenceKey)
}

// ResolveInferenceOrProvider is ResolveInference with a named provider fallback
// when URL/model empty but key is set (CLI + deploy helpers).
func ResolveInferenceOrProvider(provider, inferenceURL, inferenceModel, inferenceKey string) (string, string, string) {
	if inferenceKey == "" && inferenceURL == "" {
		return "", "", ""
	}
	if provider == "" {
		provider = ProviderNVIDIA
	}
	return ResolveInference(provider, inferenceURL, inferenceModel, inferenceKey)
}

// ResolveEmbedding returns the configured embedding backend. baseURL is empty when embeddings are
// disabled — callers skip storing the vector.
// provider is nvidia | google | custom | "".
func ResolveEmbedding(provider, embedURL, embedModel, embedKey string) (string, string, string) {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case ProviderNVIDIA, "nim", "build.nvidia":
		if embedURL == "" {
			embedURL = NVIDIABuildBaseURL
		}
		if embedModel == "" {
			embedModel = NVIDIABuildEmbedModel
		}
	case ProviderGoogle, "gemini", "google-ai":
		if embedURL == "" {
			embedURL = GoogleAIBaseURL
		}
		if embedModel == "" {
			embedModel = GoogleAIEmbedModel
		}
	}
	return embedURL, embedModel, embedKey
}

// ResolveRerank picks the active reranker back-end. Preference:
//
//  1. RERANK_BASE_URL / RERANK_MODEL / RERANK_API_KEY (new)
//  2. EMBEDDING_BASE_URL as a shared fallback — both services often live
//     behind the same TEI sidecar deployment in the cluster, so reusing
//     the embedding URL is the sane default when the operator didn't set
//     a dedicated one.
//
// Returns (baseURL, model, apiKey). baseURL empty means reranking is
// disabled and the matcher will fall back to the bi-encoder score.
func ResolveRerank(rerankURL, rerankModel, rerankKey, embedURL, embedKey string) (string, string, string) {
	if rerankURL != "" {
		return rerankURL, rerankModel, rerankKey
	}
	if embedURL != "" {
		// Caller opted into "same host, different model". The default model
		// is deliberately empty so callers notice and set RERANK_MODEL
		// explicitly — picking the embed model would be a silent bug.
		return embedURL, rerankModel, embedKey
	}
	return "", "", ""
}

// Config selects the inference back-end. BaseURL is the OpenAI-compatible
// root (e.g. https://gateway.ai.cloudflare.com/v1/<account>/<gateway>/workers-ai
// or http://ollama.ollama.svc:11434). APIKey is appended as Bearer when set;
// leave empty for Ollama.
//
// Embedding* fields are optional. If EmbeddingBaseURL is empty, Embed()
// returns nil with no error — callers treat that as "no vector stored"
// instead of failing the pipeline.
type Config struct {
	BaseURL string
	APIKey  string
	Model   string
	// MaxOutputTokens caps max_tokens on chat requests
	// (INFERENCE_MAX_OUTPUT_TOKENS). 0 uses DefaultMaxOutputTokens.
	MaxOutputTokens int
	// ContextWindowTokens is the chat model's context length
	// (INFERENCE_CONTEXT_TOKENS). When >0, max_tokens is lowered so prompt
	// plus output fit, and a prompt that cannot fit fails before the
	// request instead of the model answering 400. 0 disables the check.
	ContextWindowTokens int
	// ChatMaxConcurrency bounds simultaneous chat completion calls made
	// through this Extractor (INFERENCE_MAX_CONCURRENCY). Every chat path
	// (extraction, recipe generation, how_to_apply peel, backfill) shares
	// the one semaphore, so a process that builds one Extractor is bounded
	// process-wide. A caller waiting for a slot gives up when its ctx ends.
	// 0 disables the limit.
	ChatMaxConcurrency int
	// ChatPriority is the vLLM scheduling priority sent with every chat
	// request (INFERENCE_PRIORITY): lower runs first. Background services
	// set PriorityBackground so user-facing calls overtake them. 0 omits
	// it. WithChatPriority overrides it per call. Sent only when
	// ChatPriorityEnabled is set.
	ChatPriority int
	// ChatPriorityEnabled (INFERENCE_PRIORITY_ENABLED) sends the priority
	// field at all. Enable it only against a vLLM running
	// --scheduling-policy=priority: vLLM builds that validate the field
	// answer 400 to a non-zero priority under fcfs (the pinned nightly
	// accepts and ignores it). Off by default.
	ChatPriorityEnabled bool

	EmbeddingBaseURL string
	EmbeddingAPIKey  string
	EmbeddingModel   string
	// EmbeddingDimensions, when >0, is sent as the OpenAI-compatible
	// "dimensions" field so Matryoshka-capable models (SiliconFlow's
	// Qwen3-Embedding family) emit a fixed-width vector matching the
	// pgvector column. 0 omits it (native width — e5-large is 1024).
	EmbeddingDimensions int
	// EmbeddingInputType, when set (e.g. "passage" / "query"), is sent as
	// NVIDIA NIM / asymmetric-E5 `input_type`. Required by nv-embedqa-e5-v5
	// on integrate.api.nvidia.com; omit for providers that reject unknown
	// fields (TEI, SiliconFlow).
	EmbeddingInputType string
	// EmbeddingMaxConcurrency bounds simultaneous embedding HTTP calls made by
	// this process. 0 disables the in-process semaphore.
	EmbeddingMaxConcurrency int
	// EmbeddingMinInterval spaces embedding HTTP calls made by this process.
	// 0 disables pacing.
	EmbeddingMinInterval time.Duration

	// Reranker (cross-encoder). Hosted alongside the embedder in v1 —
	// TEI serves one model per process so we run two deployments.
	RerankBaseURL string
	RerankAPIKey  string
	RerankModel   string
	// RerankDialect selects the rerank wire format: "" / "tei" = TEI's
	// POST /rerank {query,texts} → [{index,score}]; "openai" /
	// "siliconflow" = POST /v1/rerank {model,query,documents} →
	// {results:[{index,relevance_score}]}.
	RerankDialect string

	// Registry drives per-kind extraction prompts and classifier
	// candidates. Optional — when nil the extractor uses the universal
	// prefix alone and defaults the kind to "job".
	Registry *opportunity.Registry

	// HTTPClient carries chat requests. Production callers pass
	// svc.HTTPClientManager().Client(ctx, client.WithHTTPTimeout(...)) so
	// the timeout lives on the client and OTEL propagation applies; nil
	// falls back to a Frame client with the package-level
	// extractionTimeout.
	HTTPClient HTTPDoer
	// EmbeddingHTTPClient carries embedding and rerank requests, which
	// need a much shorter timeout than chat generation. nil uses
	// HTTPClient.
	EmbeddingHTTPClient HTTPDoer
}

// chat posts an OpenAI-compatible chat completion request and returns the
// assistant's message content. When expectJSON is true we ask for strict
// JSON mode — Groq, OpenAI, and Ollama 0.3+ all accept the OpenAI shape
// `response_format: {"type":"json_object"}`. Cloudflare Workers AI wants
// a `json_schema` variant instead, so if you ever point this at CF,
// drop the flag at the call site.
func (e *Extractor) chat(ctx context.Context, prompt string, expectJSON bool) (string, error) {
	return e.chatCapped(ctx, prompt, expectJSON, 0)
}

// chatCapped is chat with max_tokens lowered to outputCap when outputCap>0,
// for prompts whose answer is known to be short: the model cannot run on
// for thousands of tokens, holding a slot and KV cache, on a bad answer.
func (e *Extractor) chatCapped(ctx context.Context, prompt string, expectJSON bool, outputCap int64) (string, error) {
	if e.baseURL == "" {
		return "", unavailable(ReasonAuthOrConfig, 0, errors.New("chat: no inference base URL configured"))
	}
	maxTokens, err := e.outputTokensFor(prompt)
	if err != nil {
		return "", err
	}
	if outputCap > 0 {
		maxTokens = min(maxTokens, outputCap)
	}
	body := map[string]any{
		"model":      e.model,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
		"stream":     false,
		"max_tokens": maxTokens,
	}
	if expectJSON {
		body["response_format"] = map[string]string{"type": "json_object"}
	}
	if p := e.chatPriorityFor(ctx); e.chatPriorityEnabled && p != 0 {
		body["priority"] = p
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("chat: marshal: %w", err)
	}
	// Retry 429 (provider rate limit) and 5xx with backoff: under bursty load a
	// shared inference tier RPM/TPM-limits us, and failing the whole extraction
	// on the first 429 drops the job. Self-pacing lets calls through.
	const maxAttempts = 4
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		content, retryAfter, done, aerr := e.chatAttempt(ctx, raw)
		if done {
			return content, aerr
		}
		lastErr = aerr
		if attempt == maxAttempts {
			break
		}
		// The slot is released during backoff so a rate-limited call does
		// not hold capacity other callers could use.
		if werr := backoffWait(ctx, attempt, retryAfter); werr != nil {
			return "", werr
		}
	}
	_, status := UnavailableReason(lastErr)
	return "", unavailable(ReasonRateOr5xx, status, fmt.Errorf("chat: rate-limited after %d attempts: %w", maxAttempts, lastErr))
}

// chatAttempt makes one chat completion request while holding a chat slot.
// done=false means the status was retryable (429/5xx); err then describes it
// and retryAfter carries the provider's Retry-After header.
func (e *Extractor) chatAttempt(ctx context.Context, raw []byte) (content, retryAfter string, done bool, err error) {
	release, err := e.acquireChatSlot(ctx)
	if err != nil {
		return "", "", true, err
	}
	defer release()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return "", "", true, fmt.Errorf("chat: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return "", "", true, unavailable(ReasonTransport, 0, fmt.Errorf("chat: request: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", resp.Header.Get("Retry-After"), false,
			unavailable(ReasonRateOr5xx, resp.StatusCode, fmt.Errorf("chat: status %d: %s", resp.StatusCode, string(b)))
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		err := fmt.Errorf("chat: status %d: %s", resp.StatusCode, string(b))
		if reason := endpointStatusReason(resp.StatusCode); reason != "" {
			err = unavailable(reason, resp.StatusCode, err)
		} else if resp.StatusCode == http.StatusBadRequest && isPriorityRejection(b) {
			// The server is not scheduling by priority: a deployment
			// mismatch, nothing about this prompt.
			err = unavailable(ReasonAuthOrConfig, resp.StatusCode, err)
		}
		return "", "", true, err
	}

	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", true, fmt.Errorf("chat: decode: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", "", true, fmt.Errorf("chat: empty choices")
	}
	return extractJSONPayload(out.Choices[0].Message.Content), "", true, nil
}

// isPriorityRejection reports whether a 400 body is vLLM refusing the
// request's priority field.
func isPriorityRejection(body []byte) bool {
	s := strings.ToLower(string(body))
	return strings.Contains(s, "priority") && (strings.Contains(s, "scheduling") || strings.Contains(s, "body.priority"))
}

// vLLM scheduling priorities (lower runs first).
const (
	// PriorityInteractive is for calls a person is waiting on.
	PriorityInteractive = 0
	// PriorityBackground is for crawling, backfills and enrichment.
	PriorityBackground = 10
)

type chatPriorityKey struct{}

// WithChatPriority returns a ctx whose chat calls carry priority p instead
// of the Extractor's configured ChatPriority.
func WithChatPriority(ctx context.Context, p int) context.Context {
	return context.WithValue(ctx, chatPriorityKey{}, p)
}

func (e *Extractor) chatPriorityFor(ctx context.Context) int {
	if p, ok := ctx.Value(chatPriorityKey{}).(int); ok {
		return p
	}
	return e.chatPriority
}

// acquireChatSlot takes one of the ChatMaxConcurrency slots, waiting until
// one frees up or ctx ends. With no limit configured it returns at once.
// Background calls (priority above PriorityInteractive) may hold at most
// ChatMaxConcurrency-1 slots, so an interactive call always has one.
func (e *Extractor) acquireChatSlot(ctx context.Context) (func(), error) {
	if e.chatSlots == nil {
		return func() {}, nil
	}
	var releaseBackground func()
	if e.backgroundSlots != nil && e.chatPriorityFor(ctx) > PriorityInteractive {
		select {
		case e.backgroundSlots <- struct{}{}:
			releaseBackground = func() { <-e.backgroundSlots }
		case <-ctx.Done():
			return nil, unavailable(ReasonCancelled, 0, fmt.Errorf("chat: waiting for an inference slot: %w", ctx.Err()))
		}
	}
	select {
	case e.chatSlots <- struct{}{}:
		return func() {
			<-e.chatSlots
			if releaseBackground != nil {
				releaseBackground()
			}
		}, nil
	case <-ctx.Done():
		if releaseBackground != nil {
			releaseBackground()
		}
		return nil, unavailable(ReasonCancelled, 0, fmt.Errorf("chat: waiting for an inference slot: %w", ctx.Err()))
	}
}

// ErrUnavailable marks a chat failure that says nothing about the request's
// content: the endpoint is down, overloaded (429/5xx after retries),
// misconfigured or refusing us (401/403/404/408), or the caller gave up
// waiting for a slot. A backfill must not count it against the listing.
// Errors about this prompt or answer (400, a malformed or empty answer) are
// not ErrUnavailable.
var ErrUnavailable = errors.New("inference unavailable")

// IsUnavailable reports whether err is ErrUnavailable or a context
// cancellation / deadline.
func IsUnavailable(err error) bool {
	return errors.Is(err, ErrUnavailable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// Reasons an inference call was unavailable (UnavailableReason; the
// howtoapply.peel.unavailable metric's reason label).
const (
	// ReasonTransport: the endpoint did not answer (connection, client
	// timeout, 408).
	ReasonTransport = "transport"
	// ReasonRateOr5xx: 429 or 5xx after retries.
	ReasonRateOr5xx = "rate_or_5xx"
	// ReasonAuthOrConfig: 401/403/404 or no endpoint configured; needs an
	// operator, waiting will not fix it.
	ReasonAuthOrConfig = "auth_or_config"
	// ReasonCancelled: the caller gave up (context cancelled or past its
	// deadline, including while waiting for an inference slot).
	ReasonCancelled = "cancelled"
)

// UnavailableError is an ErrUnavailable with its reason and HTTP status.
type UnavailableError struct {
	Reason string
	Status int // HTTP status, 0 when there was no response
	Err    error
}

func (e *UnavailableError) Error() string        { return ErrUnavailable.Error() + ": " + e.Err.Error() }
func (e *UnavailableError) Unwrap() error        { return e.Err }
func (e *UnavailableError) Is(target error) bool { return target == ErrUnavailable }

func unavailable(reason string, status int, err error) error {
	return &UnavailableError{Reason: reason, Status: status, Err: err}
}

// UnavailableReason returns why err is unavailable and its HTTP status, or
// "" when err is not an availability error.
func UnavailableReason(err error) (reason string, status int) {
	var ue *UnavailableError
	if errors.As(err, &ue) {
		return ue.Reason, ue.Status
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ReasonCancelled, 0
	}
	if errors.Is(err, ErrUnavailable) {
		return ReasonTransport, 0
	}
	return "", 0
}

// endpointStatusReason: the reason for a non-200 status that is about the
// endpoint or our access to it, not about this prompt; "" otherwise.
func endpointStatusReason(code int) string {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return ReasonAuthOrConfig
	case http.StatusRequestTimeout:
		return ReasonTransport
	}
	return ""
}

// backoffWait sleeps before a retry: the provider's Retry-After when
// present (capped 60s), else exponential with jitter (about 2,4,8s, capped
// 30s), so concurrent peels throttled together do not retry in lockstep.
// Returns ctx.Err() if the context is cancelled while waiting.
func backoffWait(ctx context.Context, attempt int, retryAfter string) error {
	wait := backoff.Jittered(2*time.Second, 30*time.Second, attempt)
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		wait = min(time.Duration(secs)*time.Second, 60*time.Second)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// extractJSONPayload returns the most likely JSON payload from a model
// response that may include markdown fences or prose. Small models
// (notably llama-3.1-8b on Workers AI) often wrap JSON in ```json ```
// and surround it with explanatory text despite "Output ONLY JSON"
// instructions. We try, in order:
//
//  1. A ```json ... ``` or ``` ... ``` fenced block.
//  2. The substring between the first '{' or '[' and its matching
//     terminator at the top level (naive but enough for well-formed
//     JSON that doesn't contain stray closing braces inside strings).
//
// If nothing looks like JSON, the raw content is returned unchanged
// and the JSON decoder will surface a meaningful error upstream.
func extractJSONPayload(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}

	// Step 1: strip surrounding ```…``` if present. Works even if the
	// closing fence was lost to a truncated response.
	if strings.HasPrefix(s, "```") {
		s = s[3:]
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
	}
	if i := strings.LastIndex(s, "```"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)

	// Step 2: if prose leads, slice from the first { or [ we find.
	if i := strings.IndexAny(s, "{["); i > 0 {
		s = s[i:]
	}
	return s
}

// rerank calls TEI's POST /rerank endpoint and returns a score per input
// text in the same order as texts. Batches larger than the service can
// absorb in one call should be chunked by the caller (TEI handles up to
// a few hundred in practice with --max-batch-tokens=16384).
func (e *Extractor) rerank(ctx context.Context, query string, texts []string) ([]float32, error) {
	if e.rerankBaseURL == "" {
		return nil, fmt.Errorf("rerank: base URL not configured")
	}
	openAI := e.rerankDialect == "openai" || e.rerankDialect == "siliconflow"
	payload := map[string]any{"query": query}
	path := "/rerank"
	if openAI {
		// OpenAI/Cohere-style rerank (e.g. SiliconFlow Qwen3-Reranker):
		// POST /v1/rerank with `documents`; `model` is required.
		path = "/v1/rerank"
		payload["documents"] = texts
		payload["model"] = e.rerankModel
		payload["return_documents"] = false
	} else {
		// TEI: POST /rerank with `texts`; model optional (single-model
		// per process, so the field is ignored there).
		payload["texts"] = texts
		if e.rerankModel != "" {
			payload["model"] = e.rerankModel
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("rerank: marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.rerankBaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("rerank: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if e.rerankAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.rerankAPIKey)
	}
	resp, err := e.embedClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("rerank: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("rerank: status %d: %s", resp.StatusCode, string(b))
	}
	// TEI v1.x — results are a top-level array of {index, score}.
	// Some deployments wrap under {"results": [...]} (and OpenAI/Cohere/
	// SiliconFlow name the field "relevance_score"); handle all shapes.
	type scored struct {
		Index          int      `json:"index"`
		Score          float32  `json:"score"`
		RelevanceScore *float32 `json:"relevance_score"`
	}
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("rerank: read body: %w", err)
	}
	var items []scored
	if err := json.Unmarshal(rawBody, &items); err != nil {
		var wrap struct {
			Results []scored `json:"results"`
		}
		if werr := json.Unmarshal(rawBody, &wrap); werr != nil {
			return nil, fmt.Errorf("rerank: decode: %w", err)
		}
		items = wrap.Results
	}
	out := make([]float32, len(texts))
	for _, s := range items {
		if s.Index >= 0 && s.Index < len(out) {
			if s.RelevanceScore != nil {
				out[s.Index] = *s.RelevanceScore
			} else {
				out[s.Index] = s.Score
			}
		}
	}
	return out, nil
}

// embed calls /v1/embeddings. Returns (nil, nil) when embeddings aren't
// configured — callers treat an empty slice as "skip storing" rather than
// failing the whole pipeline stage.
func (e *Extractor) embed(ctx context.Context, text string) ([]float32, error) {
	vecs, err := e.embedInputs(ctx, []string{text})
	if err != nil || vecs == nil {
		return nil, err
	}
	return vecs[0], nil
}

// EmbedBatch embeds several short texts in one request (at most 128, the
// gateway's per-request limit), in input order. Each text is truncated like
// Embed. Returns (nil, nil) when embeddings are not configured.
func (e *Extractor) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if len(texts) > maxEmbedBatch {
		return nil, fmt.Errorf("embed batch: %d inputs, at most %d", len(texts), maxEmbedBatch)
	}
	in := make([]string, len(texts))
	for i, t := range texts {
		in[i] = truncateText(t, maxEmbedChars)
	}
	embedCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return e.embedInputs(embedCtx, in)
}

// maxEmbedBatch is the AI gateway's (TEI --max-client-batch-size) limit.
const maxEmbedBatch = 128

func (e *Extractor) embedInputs(ctx context.Context, inputs []string) ([][]float32, error) {
	if e.embeddingBaseURL == "" {
		return nil, nil
	}
	var input any = inputs
	if len(inputs) == 1 {
		input = inputs[0]
	}
	body := map[string]any{
		"model": e.embeddingModel,
		"input": input,
	}
	// Matryoshka truncation for models that support it (Qwen3-Embedding):
	// pin the output width to the pgvector column so a model whose native
	// dimension differs can't silently break the dim guard.
	if e.embeddingDimensions > 0 {
		body["dimensions"] = e.embeddingDimensions
	}
	// NVIDIA nv-embedqa-e5-v5 (and other asymmetric E5 NIMs) require
	// input_type; TEI/OpenAI-compat hosts typically ignore or omit it.
	if e.embeddingInputType != "" {
		body["input_type"] = e.embeddingInputType
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("embed: marshal: %w", err)
	}

	const maxAttempts = 4
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		release, err := e.waitForEmbeddingTurn(ctx)
		if err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.embeddingBaseURL+"/v1/embeddings", bytes.NewReader(raw))
		if err != nil {
			release()
			return nil, fmt.Errorf("embed: new request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if e.embeddingAPIKey != "" {
			req.Header.Set("Authorization", "Bearer "+e.embeddingAPIKey)
		}
		resp, err := e.embedClient.Do(req)
		release()
		if err != nil {
			// The embeddings POST is idempotent and the worker's client has
			// no Frame retry underneath, so a transport error (connection
			// reset, EOF) is retried here with the same jittered backoff as
			// 429/5xx. A cancelled caller is never retried.
			if ctx.Err() != nil {
				// Report the cancellation, not the transport error it
				// raced with: callers branch on context.Canceled.
				return nil, fmt.Errorf("embed: request: %w (last error: %v)", ctx.Err(), err)
			}
			lastErr = fmt.Errorf("embed: request: %w", err)
			if attempt == maxAttempts {
				break
			}
			if werr := backoffWait(ctx, attempt, ""); werr != nil {
				return nil, werr
			}
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			ra := resp.Header.Get("Retry-After")
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("embed: status %d: %s", resp.StatusCode, string(b))
			if attempt == maxAttempts {
				break
			}
			if werr := backoffWait(ctx, attempt, ra); werr != nil {
				return nil, werr
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			_ = resp.Body.Close()
			if embedRejectsInput(resp.StatusCode) {
				return nil, &EmbedRejectedError{Status: resp.StatusCode, Body: string(b)}
			}
			return nil, fmt.Errorf("embed: status %d: %s", resp.StatusCode, string(b))
		}
		// OpenAI-compatible embedding responses: {data: [{embedding: [...]}]}
		var out struct {
			Data []struct {
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		err = json.NewDecoder(resp.Body).Decode(&out)
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("embed: decode: %w", err)
		}
		if len(out.Data) != len(inputs) {
			return nil, fmt.Errorf("embed: %d embeddings for %d inputs", len(out.Data), len(inputs))
		}
		vecs := make([][]float32, len(out.Data))
		for i, d := range out.Data {
			if len(d.Embedding) == 0 {
				return nil, fmt.Errorf("embed: empty embedding in response")
			}
			vecs[i] = d.Embedding
		}
		return vecs, nil
	}
	return nil, fmt.Errorf("embed: failed after %d attempts: %w", maxAttempts, lastErr)
}

// embedRejectsInput is true for the statuses that blame the request body
// (400 bad request, 413 too large, 422 unprocessable). 401/403/404 and every
// other status are configuration or service faults: retrying the same input
// later can succeed, so they must not burn an input's attempts.
func embedRejectsInput(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// EmbedRejectedError is the embedding service refusing the input itself
// (400, 413 or 422): retrying the same input cannot succeed. Anything else
// (transport errors, 401/403/404, 429, 5xx) is the service being
// unavailable or misconfigured.
type EmbedRejectedError struct {
	Status int
	Body   string
}

func (e *EmbedRejectedError) Error() string {
	return fmt.Sprintf("embed: status %d: %s", e.Status, e.Body)
}

// IsEmbedRejection reports whether err is the embedding service rejecting
// the input (EmbedRejectedError), not an outage.
func IsEmbedRejection(err error) bool {
	var r *EmbedRejectedError
	return errors.As(err, &r)
}

func (e *Extractor) waitForEmbeddingTurn(ctx context.Context) (func(), error) {
	release := func() {}
	if e.embeddingSlots != nil {
		select {
		case e.embeddingSlots <- struct{}{}:
			release = func() { <-e.embeddingSlots }
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if e.embeddingMinInterval <= 0 {
		return release, nil
	}
	e.embeddingMu.Lock()
	defer e.embeddingMu.Unlock()

	if !e.embeddingLast.IsZero() {
		wait := e.embeddingMinInterval - time.Since(e.embeddingLast)
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				release()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}
	e.embeddingLast = time.Now()
	return release, nil
}

// DefaultMaxOutputTokens is headroom for the largest JSON outputs: a full
// extraction recipe maps rules for ~50 fields and overran 4096 tokens,
// truncating the JSON. Ordinary extractions still stop early.
const DefaultMaxOutputTokens = 8192

// minOutputTokens is the smallest useful completion budget.
const minOutputTokens = 256

// estimatePromptTokens over-estimates the prompt's token count (about three
// characters per token, plus chat-template overhead) so the clamp errs on
// the side of a smaller completion rather than a 400 from the model.
func estimatePromptTokens(prompt string) int64 {
	return int64(utf8.RuneCountInString(prompt))/3 + 32
}

// outputTokensFor returns max_tokens for a chat request: the configured cap,
// lowered to fit the context window when one is configured.
func (e *Extractor) outputTokensFor(prompt string) (int64, error) {
	limit := int64(e.maxOutputTokens)
	if limit <= 0 {
		limit = DefaultMaxOutputTokens
	}
	if e.contextWindowTokens <= 0 {
		return limit, nil
	}
	remaining := int64(e.contextWindowTokens) - estimatePromptTokens(prompt)
	if remaining < minOutputTokens {
		return 0, fmt.Errorf("chat: prompt (~%d tokens) does not fit the %d-token context window (INFERENCE_CONTEXT_TOKENS)",
			estimatePromptTokens(prompt), e.contextWindowTokens)
	}
	return min(limit, remaining), nil
}

// InferenceReady reports whether a resolved chat backend (see
// ResolveInference) can be used, and why not. A custom (or unset) provider
// needs only a base URL: self-hosted gateways such as the in-cluster AI
// gateway or Ollama take no API key. Hosted providers (nvidia, google)
// reject keyless requests, so they also need a key.
func InferenceReady(provider, baseURL, apiKey string) (bool, string) {
	if strings.TrimSpace(baseURL) == "" {
		return false, "INFERENCE_BASE_URL is empty"
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderNVIDIA, "nim", "build.nvidia", ProviderGoogle, "gemini", "google-ai":
		if strings.TrimSpace(apiKey) == "" {
			return false, "INFERENCE_PROVIDER " + provider + " requires INFERENCE_API_KEY"
		}
	}
	return true, ""
}

package jobqueue

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

// UnpeeledMode decides what the public description shows for a listing whose
// how_to_apply has not been peeled yet (HOW_TO_APPLY_UNPEELED_MODE). Crawl
// does not peel inline, so a new listing waits for the bounded backfill, and
// its raw text may hold paywalled application instructions.
type UnpeeledMode string

const (
	// UnpeeledHold (default) publishes a placeholder and keeps the raw text
	// in the private description_raw column until the peel runs.
	UnpeeledHold UnpeeledMode = "hold"
	// UnpeeledExcerpt publishes the opening of the text. It can still leak
	// instructions that sit near the top of a listing.
	UnpeeledExcerpt UnpeeledMode = "excerpt"
	// UnpeeledPublish publishes the raw text at once (the old behaviour).
	UnpeeledPublish UnpeeledMode = "publish"
)

// ParseUnpeeledMode parses HOW_TO_APPLY_UNPEELED_MODE; empty means hold.
func ParseUnpeeledMode(s string) (UnpeeledMode, error) {
	switch m := UnpeeledMode(strings.ToLower(strings.TrimSpace(s))); m {
	case "":
		return UnpeeledHold, nil
	case UnpeeledHold, UnpeeledExcerpt, UnpeeledPublish:
		return m, nil
	default:
		return "", fmt.Errorf("unknown how_to_apply unpeeled mode %q (want hold, excerpt or publish)", s)
	}
}

// Peel markers in attributes.how_to_apply_peel.
const (
	PeelMarkKey = "how_to_apply_peel"
	// PeelPending: unpeeled; the raw text waits in description_raw.
	PeelPending = "pending"
	// PeelStale: peeled once, then the source edited the listing. The old
	// public description stays up; the new raw text waits for a re-peel,
	// which the backfill does first.
	PeelStale = "stale"
	// PeelOK and PeelNone: peeled, with or without instructions.
	PeelOK   = "ok"
	PeelNone = "none"
	// PeelFailed: the peel kept failing and the backfill gave up.
	PeelFailed = "failed"

	// PeelSourceKey holds PeelSourceFingerprint of the text the stored peel
	// result was made from.
	PeelSourceKey = "how_to_apply_peel_src"
	// PeelAttemptsKey and PeelFailedAtKey track backfill failures.
	PeelAttemptsKey = "how_to_apply_peel_attempts"
	PeelFailedAtKey = "how_to_apply_peel_failed_at"
)

// HeldPlaceholder is the public description of a held listing. It is kept
// well under MinPeelRunes so no backfill, including an older build still
// running during a rollout, ever peels the placeholder itself.
const HeldPlaceholder = "<p>Details coming shortly.</p>"

// PeelSpaceChars is the Unicode White_Space set (what strings.TrimSpace
// trims). SQL trims with btrim(text, PeelSpaceChars) and Go with
// TrimPeelText, so both sides measure the same text the same way.
const PeelSpaceChars = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// TrimPeelText trims PeelSpaceChars from both ends.
func TrimPeelText(s string) string { return strings.Trim(s, PeelSpaceChars) }

// PeelTextLen is the length the peel rules compare against MinPeelRunes:
// runes after TrimPeelText (SQL: length(btrim(text, PeelSpaceChars))).
func PeelTextLen(s string) int { return utf8.RuneCountInString(TrimPeelText(s)) }

// PeelAlgoVersion is the version of the peel algorithm, the prefix of every
// PeelSourceFingerprint. Bump it whenever a change to the peel could move
// text the previous one kept public (or marked as having no instructions):
// rows whose stored fingerprint carries another version are queued for a
// re-peel by the backfill (howtoapply.backlogPredicate) and no recrawl
// treats their text as already peeled.
//
// v2: contact-detail pre-check in every spelling, markup-only link segments,
// deterministic backstop for e-mail, mailto, tel and phone numbers.
const PeelAlgoVersion = "v2"

// PeelSourceFingerprint identifies the text a peel read (trimmed like
// TrimPeelText) and the algorithm version that read it: "v2:<hex>". A
// recrawl whose text has this fingerprint brings nothing new to peel, even
// when other fields changed the listing's content hash.
func PeelSourceFingerprint(s string) string {
	sum := sha256.Sum256([]byte(TrimPeelText(s)))
	return PeelAlgoVersion + ":" + hex.EncodeToString(sum[:16])
}

// MinPeelRunes is the shortest text the how-to-apply peel processes; it
// matches the backfill's default minimum.
const MinPeelRunes = 80

// excerptRunes bounds the published opening in UnpeeledExcerpt mode.
const excerptRunes = 280

// peelPrior is the stored state of a canonical row before a merge.
type peelPrior struct {
	Exists      bool
	Description string
	HowToApply  string
	Raw         string
	Mark        string
	// SourceHash is the content hash this source last delivered for the row;
	// HasSource is false when this source has not delivered it before.
	SourceHash string
	HasSource  bool
	// PeeledFrom is the stored PeelSourceKey: the fingerprint of the text
	// the current peel result was made from ("" when unknown).
	PeeledFrom string
}

// peeled: the public description is a peel result. A row with raw text
// still waiting is not peeled even if it is marked ok or none (an older
// backfill may have peeled the placeholder and marked it); only stale rows,
// peeled once and then edited, keep raw text.
func (p peelPrior) peeled() bool {
	if p.Mark == PeelStale {
		return true
	}
	if TrimPeelText(p.Raw) != "" {
		return false
	}
	return strings.TrimSpace(p.HowToApply) != "" || p.Mark == PeelOK || p.Mark == PeelNone
}

// held: the raw text waits privately behind a placeholder or excerpt.
func (p peelPrior) held() bool {
	return !p.peeled() && (p.Mark == PeelPending || p.Mark == PeelFailed || TrimPeelText(p.Raw) != "")
}

// peelPlan overrides what the generic merge wrote for the description,
// description_raw and the peel marker.
type peelPlan struct {
	// Description is the public description (column and attributes).
	Description string
	// Raw is the private text awaiting a peel; "" clears it.
	Raw string
	// Mark is the peel marker; "" removes it.
	Mark string
	// ResetFailures clears the backfill's failure state (attempts, cooldown,
	// unavailable stamp and count) when the text to peel changed.
	ResetFailures bool
}

// planPeel decides the description, raw text and marker of a merged row. It
// returns false when the generic merge result stands.
func planPeel(mode UnpeeledMode, prior peelPrior, desc, how, hash string) (peelPlan, bool) {
	if strings.TrimSpace(how) != "" {
		// The listing arrived peeled (connector or inline peel): its
		// description is public-safe and replaces any held or stale state.
		if prior.Exists && (prior.held() || prior.Mark == PeelStale) {
			return peelPlan{Description: desc, Mark: PeelOK, ResetFailures: true}, true
		}
		return peelPlan{}, false
	}
	changed := prior.HasSource && hash != "" && hash != prior.SourceHash
	if changed && prior.Mark != PeelStale && prior.PeeledFrom != "" && prior.PeeledFrom == PeelSourceFingerprint(desc) {
		// The content hash moved for another field (title, location, dates):
		// the text is the one already peeled, so the result stands. A stale
		// row keeps the usual path; its raw text is newer than the peel.
		changed = false
	}

	// Text too short to peel (the backfill skips it) is published as is:
	// holding it would leave the placeholder up for good.
	if PeelTextLen(desc) < MinPeelRunes {
		switch {
		case prior.Exists && prior.peeled():
			if !changed {
				return peelPlan{Description: prior.Description, Raw: prior.Raw, Mark: prior.Mark}, true
			}
			return peelPlan{Description: desc, Mark: PeelNone, ResetFailures: true}, true
		case prior.Exists && prior.held():
			return peelPlan{Description: desc, ResetFailures: true}, true
		default:
			return peelPlan{}, false
		}
	}

	switch {
	case prior.Exists && prior.peeled():
		// Keep the peeled public description. An edit (new content hash from
		// the same source) is stored privately and queued for a re-peel.
		pub := prior.Description
		if !changed {
			return peelPlan{Description: pub, Raw: prior.Raw, Mark: prior.Mark}, true
		}
		if mode == UnpeeledPublish {
			pub = desc
		}
		return peelPlan{Description: pub, Raw: desc, Mark: PeelStale, ResetFailures: true}, true

	case prior.Exists && prior.held():
		raw, reset := prior.Raw, false
		if changed || TrimPeelText(raw) == "" {
			raw, reset = desc, true
		}
		mark := prior.Mark
		if mark != PeelPending && mark != PeelFailed || (reset && mark == PeelFailed) {
			mark = PeelPending
		}
		pub := publicUnpeeled(mode, raw)
		if mark == PeelFailed {
			pub = GivenUpPublic(mode, raw)
		}
		return peelPlan{Description: pub, Raw: raw, Mark: mark, ResetFailures: reset}, true

	case mode == UnpeeledPublish:
		return peelPlan{}, false

	default:
		// New listing, or a legacy row published before holding existed.
		return peelPlan{Description: publicUnpeeled(mode, desc), Raw: desc, Mark: PeelPending, ResetFailures: true}, true
	}
}

// publicUnpeeled is what an unpeeled listing shows publicly.
func publicUnpeeled(mode UnpeeledMode, raw string) string {
	switch mode {
	case UnpeeledPublish:
		return raw
	case UnpeeledExcerpt:
		return ExcerptHTML(raw)
	}
	return HeldPlaceholder
}

// GivenUpPublic is what a held listing shows once the backfill gave up
// peeling it: the opening of the text (the raw text in publish mode), so a
// listing the model cannot handle does not keep the placeholder for good.
func GivenUpPublic(mode UnpeeledMode, raw string) string {
	if mode == UnpeeledPublish {
		return raw
	}
	return ExcerptHTML(raw)
}

// ExcerptHTML is the opening of the text as one escaped paragraph, or the
// placeholder when there is no text.
func ExcerptHTML(raw string) string {
	if ex := excerpt(raw, excerptRunes); ex != "" {
		return "<p>" + html.EscapeString(ex) + "</p>"
	}
	return HeldPlaceholder
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// excerpt returns the opening n runes of the text in an HTML or Markdown
// description, cut at a word boundary.
func excerpt(s string, n int) string {
	text := strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(s, " "))), " ")
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	r := []rune(text)[:n]
	cut := string(r)
	if i := strings.LastIndexByte(cut, ' '); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.") + "…"
}

// loadPeelPrior reads the row's peel state and the content hash this source
// last delivered for it. The caller holds the listing's optimistic guard.
func loadPeelPrior(tx *gorm.DB, canonicalID, sourceID, externalID string) (peelPrior, error) {
	var rows []struct {
		Description, HowToApply, Raw, Mark, PeeledFrom string
		SourceHash                                     *string
	}
	if err := tx.Raw(`SELECT COALESCE(o.description,'') AS description, COALESCE(o.how_to_apply,'') AS how_to_apply,
			COALESCE(o.description_raw,'') AS raw, COALESCE(o.attributes->>'how_to_apply_peel','') AS mark,
			COALESCE(o.attributes->>'how_to_apply_peel_src','') AS peeled_from,
			os.content_hash AS source_hash
		FROM opportunities o
		LEFT JOIN opportunity_sources os
		  ON os.canonical_id = o.canonical_id AND os.source_id = ? AND os.external_id = ?
		WHERE o.canonical_id = ?`, sourceID, externalID, canonicalID).Scan(&rows).Error; err != nil {
		return peelPrior{}, fmt.Errorf("load peel state: %w", err)
	}
	if len(rows) == 0 {
		return peelPrior{}, nil
	}
	r := rows[0]
	p := peelPrior{Exists: true, Description: r.Description, HowToApply: r.HowToApply, Raw: r.Raw, Mark: r.Mark, PeeledFrom: r.PeeledFrom}
	if r.SourceHash != nil && *r.SourceHash != "" {
		p.SourceHash, p.HasSource = *r.SourceHash, true
	}
	return p, nil
}

// applyPeelPlan writes the plan over the generic merge result.
func applyPeelPlan(tx *gorm.DB, canonicalID string, plan peelPlan) error {
	if err := tx.Exec(`UPDATE opportunities SET
			description = NULLIF(?,''),
			description_raw = NULLIF(?,''),
			attributes = (CASE WHEN ? = '' THEN attributes - 'how_to_apply_peel'
			                   ELSE attributes || jsonb_build_object('how_to_apply_peel', ?::text) END)
			             - (CASE WHEN ? THEN ARRAY['how_to_apply_peel_attempts','how_to_apply_peel_failed_at','how_to_apply_peel_error',
			                                   'how_to_apply_peel_unavailable_at','how_to_apply_peel_unavailable_count'] ELSE ARRAY[]::text[] END)
			             || jsonb_build_object('description', ?::text)
		WHERE canonical_id = ?`,
		plan.Description, plan.Raw, plan.Mark, plan.Mark, plan.ResetFailures, plan.Description, canonicalID).Error; err != nil {
		return fmt.Errorf("apply peel plan: %w", err)
	}
	return nil
}

// withDescription marshals attrs with description replaced.
func withDescription(attrs map[string]any, description string) ([]byte, error) {
	out := make(map[string]any, len(attrs)+1)
	maps.Copy(out, attrs)
	out["description"] = description
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal attributes: %w", err)
	}
	return b, nil
}

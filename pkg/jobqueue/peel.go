package jobqueue

import (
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

	// PeelAttemptsKey and PeelFailedAtKey track backfill failures.
	PeelAttemptsKey = "how_to_apply_peel_attempts"
	PeelFailedAtKey = "how_to_apply_peel_failed_at"
)

// HeldPlaceholder is the public description of a held listing.
const HeldPlaceholder = "<p>Full details for this listing are being prepared and will appear shortly.</p>"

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
}

func (p peelPrior) peeled() bool {
	return strings.TrimSpace(p.HowToApply) != "" || p.Mark == PeelOK || p.Mark == PeelNone || p.Mark == PeelStale
}

func (p peelPrior) held() bool {
	return p.Mark == PeelPending || p.Mark == PeelFailed || strings.TrimSpace(p.Raw) != ""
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
	// ResetFailures clears the failure count when the text to peel changed.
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

	// Text too short to peel (the backfill skips it) is published as is:
	// holding it would leave the placeholder up for good.
	if utf8.RuneCountInString(strings.TrimSpace(desc)) < MinPeelRunes {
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
		if changed || strings.TrimSpace(raw) == "" {
			raw, reset = desc, true
		}
		mark := prior.Mark
		if mark == "" || (reset && mark == PeelFailed) {
			mark = PeelPending
		}
		return peelPlan{Description: publicUnpeeled(mode, raw), Raw: raw, Mark: mark, ResetFailures: reset}, true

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
		if ex := excerpt(raw, excerptRunes); ex != "" {
			return "<p>" + html.EscapeString(ex) + "</p>"
		}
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

// loadPeelPrior reads, and locks, the row's peel state and the content hash
// this source last delivered for it.
func loadPeelPrior(tx *gorm.DB, canonicalID, sourceID, externalID string) (peelPrior, error) {
	var rows []struct {
		Description, HowToApply, Raw, Mark string
		SourceHash                         *string
	}
	if err := tx.Raw(`SELECT COALESCE(o.description,'') AS description, COALESCE(o.how_to_apply,'') AS how_to_apply,
			COALESCE(o.description_raw,'') AS raw, COALESCE(o.attributes->>'how_to_apply_peel','') AS mark,
			os.content_hash AS source_hash
		FROM opportunities o
		LEFT JOIN opportunity_sources os
		  ON os.canonical_id = o.canonical_id AND os.source_id = ? AND os.external_id = ?
		WHERE o.canonical_id = ?
		FOR UPDATE OF o`, sourceID, externalID, canonicalID).Scan(&rows).Error; err != nil {
		return peelPrior{}, fmt.Errorf("load peel state: %w", err)
	}
	if len(rows) == 0 {
		return peelPrior{}, nil
	}
	r := rows[0]
	p := peelPrior{Exists: true, Description: r.Description, HowToApply: r.HowToApply, Raw: r.Raw, Mark: r.Mark}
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
			             - (CASE WHEN ? THEN ARRAY['how_to_apply_peel_attempts','how_to_apply_peel_failed_at'] ELSE ARRAY[]::text[] END)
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

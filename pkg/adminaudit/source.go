package adminaudit

import "github.com/stawi-opportunities/opportunities/pkg/domain"

// SourceView is the part of a source the audit log keeps: what an operator
// can change, not the system-maintained counters.
type SourceView struct {
	Type                      domain.SourceType   `json:"type"`
	Name                      string              `json:"name"`
	BaseURL                   string              `json:"base_url"`
	Country                   string              `json:"country"`
	Language                  string              `json:"language"`
	Status                    domain.SourceStatus `json:"status"`
	Priority                  domain.Priority     `json:"priority"`
	CrawlIntervalSec          int                 `json:"crawl_interval_sec"`
	Kinds                     []string            `json:"kinds"`
	ListingPath               string              `json:"listing_path"`
	AutoApprove               bool                `json:"auto_approve"`
	FrontierEnabled           bool                `json:"frontier_enabled"`
	ExtractionPromptExtension string              `json:"extraction_prompt_extension,omitempty"`
	RequiredAttributesByKind  map[string][]string `json:"required_attributes_by_kind,omitempty"`
	RejectionReason           string              `json:"rejection_reason,omitempty"`
}

// SourceSnapshot returns the audit view of s (nil for nil).
func SourceSnapshot(s *domain.Source) any {
	if s == nil {
		return nil
	}
	return SourceView{
		Type: s.Type, Name: s.Name, BaseURL: s.BaseURL, Country: s.Country, Language: s.Language,
		Status: s.Status, Priority: s.Priority, CrawlIntervalSec: s.CrawlIntervalSec,
		Kinds: s.Kinds, ListingPath: s.ListingPath, AutoApprove: s.AutoApprove,
		FrontierEnabled: s.FrontierEnabled, ExtractionPromptExtension: s.ExtractionPromptExtension,
		RequiredAttributesByKind: s.RequiredAttributesByKind, RejectionReason: s.RejectionReason,
	}
}

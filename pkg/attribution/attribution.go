// Package attribution lists the sources whose terms require a listing page
// to credit them (credits.json) and finds the credit a listing owes.
//
// A credit belongs to a source (source_type, base_url, as seeded). The api's
// public reads cannot reach the crawl database's sources table, so a
// listing is matched through its lineage instead: the board URL a source
// recorded for it (opportunity_sources.source_url or apply_url) on one of
// the source's listing hosts. The listing's displayed apply_url may point
// elsewhere (an employer's own page), so it is never used.
package attribution

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

//go:embed credits.json
var creditsJSON []byte

// Credit is one source's attribution duty.
type Credit struct {
	// Name is what the listing page shows ("Source: RemoteOK").
	Name string `json:"name"`
	// SourceType and BaseURL name the source as its seed does.
	SourceType string `json:"source_type"`
	BaseURL    string `json:"base_url"`
	// Hosts are the hosts of the source's listing pages (subdomains
	// included).
	Hosts []string `json:"hosts"`
	// Terms records what the source's terms ask.
	Terms string `json:"terms"`
}

// Listing is the credit a listing page shows: the source's name and a
// followed link to the listing on the source's site.
type Listing struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// credits is the parsed credit list. The file is embedded, so a list that
// does not parse, is empty, or names a source without hosts is a build
// defect: the process fails at start rather than running without the
// credits and link-backs the sources' terms require (fail closed).
var credits = mustParse(creditsJSON)

func mustParse(raw []byte) []Credit {
	list, err := parse(raw)
	if err != nil {
		panic(fmt.Sprintf("attribution: %v", err))
	}
	return list
}

func parse(raw []byte) ([]Credit, error) {
	var list []Credit
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("parse credits.json: %w", err)
	}
	if len(list) == 0 {
		return nil, errors.New("credits.json lists no sources")
	}
	for _, c := range list {
		if strings.TrimSpace(c.Name) == "" || len(c.Hosts) == 0 {
			return nil, fmt.Errorf("credits.json: source %q has no name or no hosts", c.Name)
		}
	}
	return list, nil
}

// Credits returns a copy of the bundled credit list.
func Credits() []Credit {
	out := make([]Credit, len(credits))
	for i, c := range credits {
		c.Hosts = append([]string(nil), c.Hosts...)
		out[i] = c
	}
	return out
}

// For returns the credit owed for a listing a source recorded at boardURL
// (a lineage row's source_url or apply_url): the source's name and boardURL
// itself, when boardURL is an http(s) page on a credited source's host.
func For(boardURL string) (Listing, bool) {
	u, err := url.Parse(strings.TrimSpace(boardURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return Listing{}, false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, c := range credits {
		for _, h := range c.Hosts {
			if host == h || strings.HasSuffix(host, "."+h) {
				return Listing{Name: c.Name, URL: u.String()}, true
			}
		}
	}
	return Listing{}, false
}

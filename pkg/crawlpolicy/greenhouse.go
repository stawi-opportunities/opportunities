package crawlpolicy

import (
	"net/url"
	"path"
	"strings"
)

// GreenhouseBoard is a Greenhouse job board whose employer's terms forbid
// copying, republishing or commercial reuse of its content. Greenhouse is
// one host for every employer, so the deny list is by board token, not host.
type GreenhouseBoard struct {
	Board    string
	Employer string
	// Terms quotes the clause and where it was read.
	Terms string
}

const oneAcreFundTerms = `oneacrefund.org/terms-of-use (read 2026-11-30): "you agree not to … copy, reproduce, transmit, publish, display, distribute, commercially exploit …"`

// greenhouseBoardsForbidden is the deny list.
var greenhouseBoardsForbidden = []GreenhouseBoard{
	{Board: "oneacrefund", Employer: "One Acre Fund", Terms: oneAcreFundTerms},
	{Board: "oafkenya", Employer: "One Acre Fund (Kenya)", Terms: oneAcreFundTerms},
}

// ForbiddenGreenhouseBoards returns a copy of the deny list.
func ForbiddenGreenhouseBoards() []GreenhouseBoard {
	return append([]GreenhouseBoard(nil), greenhouseBoardsForbidden...)
}

// greenhouseBoardsOf returns the board tokens a Greenhouse URL names: the
// API's /v1/boards/{board}, a hosted board's /{board}, and the embed's
// ?for={board}. The path is decoded and cleaned first, as the server would.
// A bare host or a host outside greenhouse.io names none.
func greenhouseBoardsOf(rawURL string) []string {
	if !strings.Contains(rawURL, "://") {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host != "greenhouse.io" && !strings.HasSuffix(host, ".greenhouse.io") {
		return nil
	}
	var boards []string
	segs := strings.Split(strings.Trim(path.Clean("/"+decodeLoose(u.EscapedPath())), "/"), "/")
	switch {
	case len(segs) >= 3 && strings.EqualFold(segs[0], "v1") && strings.EqualFold(segs[1], "boards"):
		boards = append(boards, segs[2])
	case len(segs) >= 1 && segs[0] != "":
		boards = append(boards, segs[0])
	}
	for _, part := range strings.Split(u.RawQuery, "&") {
		k, v, _ := strings.Cut(part, "=")
		if strings.EqualFold(strings.TrimSpace(decodeLoose(k)), "for") {
			boards = append(boards, decodeLoose(v))
		}
	}
	for i, b := range boards {
		boards[i] = strings.TrimSpace(b)
	}
	return boards
}

// greenhouseBoardForbidden reports whether rawURL is on a denied board.
func greenhouseBoardForbidden(rawURL string) bool {
	for _, b := range greenhouseBoardsOf(rawURL) {
		for _, f := range greenhouseBoardsForbidden {
			if strings.EqualFold(b, f.Board) {
				return true
			}
		}
	}
	return false
}

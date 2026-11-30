package recipe

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
)

func init() {
	transformRegistry["id_query_link"] = func(s string, _ transformCtx) (string, error) {
		return idQueryLink(s), nil
	}
}

// idQueryLink turns a posting id into the relative link a single-page
// portal opens it with: "/?q=" and the base64 of {"id": id}, which the
// MIFOTRA portal decodes and matches against its open adverts. An empty
// id gives "". Pair it with absolute_url.
func idQueryLink(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	b, err := json.Marshal(map[string]string{"id": id})
	if err != nil {
		return ""
	}
	return "/?q=" + url.QueryEscape(base64.StdEncoding.EncodeToString(b))
}

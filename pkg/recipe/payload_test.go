package recipe

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// byteObject wraps doc the way MIFOTRA's API answers: the bytes of its zlib
// stream keyed by index under "_data_".
func byteObject(t *testing.T, doc string) []byte {
	t.Helper()
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, err := w.Write([]byte(doc))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	m := map[string]int{}
	for i, b := range z.Bytes() {
		m[fmt.Sprint(i)] = int(b)
	}
	raw, err := json.Marshal(map[string]any{"_data_": m})
	require.NoError(t, err)
	return raw
}

func TestDecodePayload(t *testing.T) {
	good := byteObject(t, `[{"id":"1"}]`)
	cases := []struct {
		name, encoding string
		raw            []byte
		want           string
		wantErr        bool
	}{
		{"plain JSON passes through", "", []byte(`{"a":1}`), `{"a":1}`, false},
		{"zlib byte object inflates", PayloadZlibByteObject, good, `[{"id":"1"}]`, false},
		{"not an object", PayloadZlibByteObject, []byte(`[1,2]`), "", true},
		{"no _data_", PayloadZlibByteObject, []byte(`{"data":{}}`), "", true},
		{"index gap", PayloadZlibByteObject, []byte(`{"_data_":{"0":120,"2":156}}`), "", true},
		{"byte out of range", PayloadZlibByteObject, []byte(`{"_data_":{"0":300}}`), "", true},
		{"not zlib", PayloadZlibByteObject, []byte(`{"_data_":{"0":1,"1":2}}`), "", true},
		{"unknown encoding", "gzip", good, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodePayload(tc.encoding, tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// A payload that would inflate past the cap is refused, not read whole.
func TestDecodePayloadRefusesAZlibBomb(t *testing.T) {
	raw := byteObject(t, strings.Repeat("a", maxInflatedPayload+10))
	_, err := decodePayload(PayloadZlibByteObject, raw)
	require.ErrorContains(t, err, "inflates past")
}

func TestEncodingValidatesOnlyInAPIMode(t *testing.T) {
	r := Recipe{Acquisition: "api", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "api", Encoding: PayloadZlibByteObject, Pagination: Pagination{Mode: "none"}},
		Detail: DetailRule{
			Title: FieldExtractor{From: []string{"record"}, JSONPath: "$.t"}, Description: FieldExtractor{From: []string{"record"}, JSONPath: "$.d"},
			IssuingEntity: FieldExtractor{From: []string{"record"}, JSONPath: "$.e"}, ApplyURL: FieldExtractor{From: []string{"record"}, JSONPath: "$.u"},
		}}
	require.NoError(t, r.Validate())
	r.List.Encoding = "brotli"
	require.ErrorContains(t, r.Validate(), "list.encoding")
	r.List.Encoding, r.Acquisition, r.List.Mode = PayloadZlibByteObject, "selectors", "selector"
	require.ErrorContains(t, r.Validate(), "list.encoding")
}

// A recipe cannot ask for a longer wait between requests than the run
// lease leaves room for.
func TestDelayAboveTheCrawlDelayCapIsInvalid(t *testing.T) {
	r := Recipe{Acquisition: "api", Kind: KindRule{Mode: "fixed", Fixed: "job"},
		List: ListRule{Mode: "api", Pagination: Pagination{Mode: "none", DelayMs: 120000}},
		Detail: DetailRule{
			Title: FieldExtractor{From: []string{"record"}, JSONPath: "$.t"}, Description: FieldExtractor{From: []string{"record"}, JSONPath: "$.d"},
			IssuingEntity: FieldExtractor{From: []string{"record"}, JSONPath: "$.e"}, ApplyURL: FieldExtractor{From: []string{"record"}, JSONPath: "$.u"},
		}}
	require.NoError(t, r.Validate(), "120s is the cap")
	r.List.Pagination.DelayMs = 120001
	require.ErrorContains(t, r.Validate(), "delay_ms")
}

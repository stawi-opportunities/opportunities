package recipe

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// PayloadZlibByteObject is the list.encoding of an API that answers
// {"_data_": {"0": 120, "1": 156, ...}}: the bytes of a zlib stream, keyed
// by their index, whose inflated content is the JSON document (Rwanda's
// MIFOTRA recruitment portal). It is a transport encoding the site's own
// page decodes in the browser, not an access control.
const PayloadZlibByteObject = "zlib_byte_object"

// maxInflatedPayload bounds an inflated payload (a zlib bomb would
// otherwise expand without limit).
const maxInflatedPayload = 32 << 20

var validPayloadEncodings = map[string]bool{PayloadZlibByteObject: true}

// decodePayload returns the JSON document an API response carries under
// the recipe's list.encoding ("" is plain JSON, returned as is).
func decodePayload(encoding string, raw []byte) ([]byte, error) {
	switch encoding {
	case "":
		return raw, nil
	case PayloadZlibByteObject:
		return inflateByteObject(raw)
	default:
		return nil, fmt.Errorf("unknown list.encoding %q", encoding)
	}
}

func inflateByteObject(raw []byte) ([]byte, error) {
	var env struct {
		Data map[string]int `json:"_data_"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("zlib byte object: %w", err)
	}
	if len(env.Data) == 0 {
		return nil, errors.New("zlib byte object: no _data_")
	}
	buf := make([]byte, len(env.Data))
	for k, v := range env.Data {
		i, err := strconv.Atoi(k)
		if err != nil || i < 0 || i >= len(buf) {
			return nil, fmt.Errorf("zlib byte object: key %q is not an index below %d", k, len(buf))
		}
		if v < 0 || v > 255 {
			return nil, fmt.Errorf("zlib byte object: byte %d at %d out of range", v, i)
		}
		buf[i] = byte(v)
	}
	zr, err := zlib.NewReader(bytes.NewReader(buf))
	if err != nil {
		return nil, fmt.Errorf("zlib byte object: %w", err)
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(io.LimitReader(zr, maxInflatedPayload+1))
	if err != nil {
		return nil, fmt.Errorf("zlib byte object: inflate: %w", err)
	}
	if len(out) > maxInflatedPayload {
		return nil, fmt.Errorf("zlib byte object: inflates past %d bytes", maxInflatedPayload)
	}
	return out, nil
}

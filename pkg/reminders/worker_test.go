package reminders

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSafeMeetingLink(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"https", " https://meet.example.com/abc?x=1 ", "https://meet.example.com/abc?x=1"},
		{"http", "http://meet.example.com/room", "http://meet.example.com/room"},
		{"javascript rejected", "javascript:alert(1)", ""},
		{"data rejected", "data:text/html,<script>alert(1)</script>", ""},
		{"ftp rejected", "ftp://files.example.com/x", ""},
		{"relative rejected", "/meeting/abc", ""},
		{"missing host rejected", "https:///meeting", ""},
		{"credentials rejected", "https://user:pass@meet.example.com/abc", ""},
		{"whitespace rejected", "https://meet.example.com/a b", ""},
		{"too long rejected", "https://meet.example.com/" + string(make([]byte, 1001)), ""},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, safeMeetingLink(tc.in))
		})
	}
}

func TestFormatInterviewTime(t *testing.T) {
	t.Parallel()
	require.Equal(t, "", formatInterviewTime(nil))
	zero := time.Time{}
	require.Equal(t, "", formatInterviewTime(&zero))
	at := time.Date(2027, 1, 5, 9, 30, 0, 0, time.UTC)
	require.Equal(t, "Tue, 5 Jan 2027 09:30 UTC", formatInterviewTime(&at))
}

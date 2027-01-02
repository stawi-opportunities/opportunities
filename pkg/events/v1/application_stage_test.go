package eventsv1

import "testing"

func TestApplicationStageDedupeKey_StablePerApplicationRevision(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		appID      string
		revision   int64
		want       string
		notEqualTo string
	}{
		{
			name: "first revision", appID: "ats-app-1", revision: 1,
			want: "ats_stage:ats-app-1:1", notEqualTo: "ats_stage:ats-app-1:2",
		},
		{
			name: "later revision", appID: "ats-app-1", revision: 12,
			want: "ats_stage:ats-app-1:12", notEqualTo: "ats_stage:ats-app-2:12",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ApplicationStageDedupeKey(tc.appID, tc.revision)
			if got != tc.want {
				t.Fatalf("ApplicationStageDedupeKey(%q, %d) = %q, want %q", tc.appID, tc.revision, got, tc.want)
			}
			if again := ApplicationStageDedupeKey(tc.appID, tc.revision); again != got {
				t.Fatalf("key is not deterministic: %q then %q", got, again)
			}
			if got == tc.notEqualTo {
				t.Fatalf("different application or revision collided on %q", got)
			}
		})
	}
}

// A replay of the same application revision must produce the same key even
// when the outbox event id changes (for example after a republish). The key
// depends only on the ATS application id and revision.
func TestApplicationStageDedupeKey_IgnoresEventID(t *testing.T) {
	t.Parallel()
	got := ApplicationStageDedupeKey("ats-app-7", 3)
	if got != "ats_stage:ats-app-7:3" {
		t.Fatalf("unexpected key %q", got)
	}
}

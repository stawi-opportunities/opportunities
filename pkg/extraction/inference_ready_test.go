package extraction

import "testing"

func TestInferenceReady(t *testing.T) {
	tests := []struct {
		name, provider, base, key string
		want                      bool
	}{
		{name: "in-cluster gateway needs no key", provider: "custom", base: "http://ai-gateway.prod-ai.svc.cluster.local", want: true},
		{name: "unset provider with a URL is custom", base: "http://ollama:11434", want: true},
		{name: "hosted provider without key", provider: "nvidia", base: NVIDIABuildBaseURL, want: false},
		{name: "hosted provider with key", provider: "nvidia", base: NVIDIABuildBaseURL, key: "k", want: true},
		{name: "google without key", provider: "google", base: GoogleAIBaseURL, want: false},
		{name: "no base URL", provider: "custom", key: "k", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := InferenceReady(tc.provider, tc.base, tc.key)
			if got != tc.want {
				t.Fatalf("InferenceReady(%q, %q, key=%t) = %t (%s), want %t", tc.provider, tc.base, tc.key != "", got, reason, tc.want)
			}
			if !got && reason == "" {
				t.Fatal("a disabled backend must say why")
			}
		})
	}
}

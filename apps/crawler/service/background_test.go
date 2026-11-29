package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/background"
)

func TestBackgroundLoops_EnablesEachConfiguredLoop(t *testing.T) {
	cases := []struct {
		name               string
		overdue, retention time.Duration
		want               []string
	}{
		{name: "both enabled run together", overdue: time.Minute, retention: time.Hour, want: []string{"internal-overdue", "crawl-retention"}},
		{name: "overdue only", overdue: time.Minute, want: []string{"internal-overdue"}},
		{name: "retention only", retention: time.Hour, want: []string{"crawl-retention"}},
		{name: "none", want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ran := make(chan string, 2)
			loop := func(name string) func(context.Context) error {
				return func(ctx context.Context) error {
					ran <- name
					<-ctx.Done()
					return nil
				}
			}
			loops := BackgroundLoops(tc.overdue, loop("internal-overdue"), tc.retention, loop("crawl-retention"))
			require.Equal(t, tc.want, background.Names(loops...))

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- background.Consumer(loops...)(ctx) }()
			got := map[string]bool{}
			for range tc.want {
				select {
				case n := <-ran:
					got[n] = true
				case <-time.After(5 * time.Second):
					t.Fatalf("only %v of %v started", got, tc.want)
				}
			}
			cancel()
			require.NoError(t, <-done)
			require.Len(t, got, len(tc.want))
		})
	}
}

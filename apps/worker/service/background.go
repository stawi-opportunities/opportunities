package service

import "github.com/stawi-opportunities/opportunities/pkg/background"

// BackgroundLoops is every long-running loop of the worker: the ingest drain
// (job_ingest_queue → product catalog), the catalog-command runner, the
// retention expiry sweep (nil disables it) and, when embeddings are
// configured, the listing re-embed loop (nil disables it). They
// are registered together with background.Option; registering each with
// frame.WithBackgroundConsumer kept only the last, and the drain never ran.
func BackgroundLoops(processor *PostgresProcessor, commands *CatalogCommandRunner, expiry *CatalogExpiry, reembed *Reembedder) []background.Loop {
	loops := []background.Loop{
		{Name: "ingest-drain", Run: processor.Run},
		{Name: "catalog-commands", Run: commands.Run},
	}
	if expiry != nil {
		loops = append(loops, background.Loop{Name: "catalog-expiry", Run: expiry.Run})
	}
	if reembed != nil {
		loops = append(loops, background.Loop{Name: "listing-reembed", Run: reembed.Run})
	}
	return loops
}

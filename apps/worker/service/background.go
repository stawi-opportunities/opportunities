package service

import "github.com/stawi-opportunities/opportunities/pkg/background"

// BackgroundLoops is every long-running loop of the worker: the ingest drain
// (job_ingest_queue → product catalog), the catalog-command runner and the
// retention expiry sweep (nil disables it). They
// are registered together with background.Option; registering each with
// frame.WithBackgroundConsumer kept only the last, and the drain never ran.
func BackgroundLoops(processor *PostgresProcessor, commands *CatalogCommandRunner, expiry *CatalogExpiry) []background.Loop {
	loops := []background.Loop{
		{Name: "ingest-drain", Run: processor.Run},
		{Name: "catalog-commands", Run: commands.Run},
	}
	if expiry != nil {
		loops = append(loops, background.Loop{Name: "catalog-expiry", Run: expiry.Run})
	}
	return loops
}

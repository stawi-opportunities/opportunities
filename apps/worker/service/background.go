package service

import "github.com/stawi-opportunities/opportunities/pkg/background"

// BackgroundLoops is every long-running loop of the worker: the ingest drain
// (job_ingest_queue → product catalog) and the catalog-command runner. They
// are registered together with background.Option; registering each with
// frame.WithBackgroundConsumer kept only the last, and the drain never ran.
func BackgroundLoops(processor *PostgresProcessor, commands *CatalogCommandRunner) []background.Loop {
	return []background.Loop{
		{Name: "ingest-drain", Run: processor.Run},
		{Name: "catalog-commands", Run: commands.Run},
	}
}

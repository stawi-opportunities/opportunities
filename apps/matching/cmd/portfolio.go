package main

import (
	"context"
	"strings"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
)

// newPortfolioService wires the portfolio service. Photos go to the private
// R2 bucket PORTFOLIO_BUCKET when it and R2 credentials are set, else to the platform files
// service (private media, the seeker as accessor). Without either, or
// without a signing secret, photos answer "storage unavailable" while work
// entries and links keep working.
func newPortfolioService(ctx context.Context, cfg *candidatesconfig.CandidatesConfig,
	dbFn func(context.Context, bool) *gorm.DB, files *placement.FilesServiceStore) *portfolio.Service {
	log := util.Log(ctx)
	var objects archive.ObjectStore
	// Photos never share the CV archive bucket: R2 is used only with a
	// dedicated PORTFOLIO_BUCKET.
	bucket := strings.TrimSpace(cfg.PortfolioBucket)
	if cfg.R2AccessKeyID != "" && cfg.R2SecretAccessKey != "" && (cfg.R2AccountID != "" || cfg.R2Endpoint != "") && bucket != "" {
		objects = archive.NewS3Objects(archive.S3ObjectsConfig{
			AccountID:       cfg.R2AccountID,
			AccessKeyID:     cfg.R2AccessKeyID,
			SecretAccessKey: cfg.R2SecretAccessKey,
			Bucket:          bucket,
			Endpoint:        cfg.R2Endpoint,
		})
		log.WithField("bucket", bucket).Info("portfolio: photos in the dedicated private R2 bucket")
	} else if files != nil {
		objects = &placement.FilesObjects{Store: files}
		log.Info("portfolio: photos in the platform files service (private)")
	} else {
		log.Warn("portfolio: no R2 credentials or files service — photo uploads disabled (work entries and links still work)")
	}
	// A dedicated key only: reusing another secret would tie photo links to
	// its rotation and mix purposes. Without it the portfolio is off (the
	// seeker tab stays hidden, Hire says "not available yet").
	signer, err := portfolio.NewSigner(cfg.PortfolioURLSigningKey, cfg.PortfolioPhotoBaseURL, portfolio.DefaultURLTTL, nil)
	if err != nil {
		log.WithError(err).Warn("portfolio: PORTFOLIO_URL_SIGNING_KEY unset or too short — portfolio routes are off")
		signer = nil
	}
	return portfolio.NewService(portfolio.NewGormRepository(dbFn), objects, signer, portfolio.DefaultLimits)
}

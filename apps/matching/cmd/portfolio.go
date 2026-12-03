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
// R2 bucket when matching has R2 credentials, else to the platform files
// service (private media, the seeker as accessor). Without either, or
// without a signing secret, photos answer "storage unavailable" while work
// entries and links keep working.
func newPortfolioService(ctx context.Context, cfg *candidatesconfig.CandidatesConfig,
	dbFn func(context.Context, bool) *gorm.DB, files *placement.FilesServiceStore) *portfolio.Service {
	log := util.Log(ctx)
	var objects archive.ObjectStore
	bucket := strings.TrimSpace(cfg.PortfolioBucket)
	if bucket == "" {
		bucket = cfg.R2ArchiveBucket
	}
	if cfg.R2AccessKeyID != "" && cfg.R2SecretAccessKey != "" && (cfg.R2AccountID != "" || cfg.R2Endpoint != "") && bucket != "" {
		objects = archive.NewS3Objects(archive.S3ObjectsConfig{
			AccountID:       cfg.R2AccountID,
			AccessKeyID:     cfg.R2AccessKeyID,
			SecretAccessKey: cfg.R2SecretAccessKey,
			Bucket:          bucket,
			Endpoint:        cfg.R2Endpoint,
		})
		log.Info("portfolio: photos in the private R2 bucket")
	} else if files != nil {
		objects = &placement.FilesObjects{Store: files}
		log.Info("portfolio: photos in the platform files service (private)")
	} else {
		log.Warn("portfolio: no R2 credentials or files service — photo uploads disabled (work entries and links still work)")
	}
	// The key is derived (HMAC with a fixed label) from the first secret
	// this deployment has, so no new secret is needed: an explicit key, then
	// secrets only matching holds, then the platform signer key.
	secret := ""
	for _, s := range []string{cfg.PortfolioURLSigningKey, cfg.R2SecretAccessKey, cfg.CheckoutInternalToken,
		cfg.BillingWebhookSecret, cfg.AdminSharedSecret, cfg.Oauth2SignerAPIKey} {
		if strings.TrimSpace(s) != "" {
			secret = s
			break
		}
	}
	signer, err := portfolio.NewSigner(secret, cfg.PortfolioPhotoBaseURL, portfolio.DefaultURLTTL, nil)
	if err != nil {
		log.WithError(err).Warn("portfolio: no URL signing secret — photos cannot be served")
		signer = nil
	}
	return portfolio.NewService(portfolio.NewGormRepository(dbFn), objects, signer, portfolio.DefaultLimits)
}

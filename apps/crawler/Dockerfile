ARG TARGETOS
ARG TARGETARCH

FROM --platform=$BUILDPLATFORM golang:1.26 AS builder

ARG TARGETOS
ARG TARGETARCH

WORKDIR /app

ARG REPOSITORY
ARG VERSION=dev
ARG REVISION=none
ARG BUILDTIME

COPY go.mod go.sum ./
RUN go mod download

COPY ./apps/crawler ./apps/crawler
COPY ./pkg ./pkg
# package ui embeds the free-tier limits and the plan catalog (ui/freetier.go: data/free_tier.json and
# data/plans.json); pkg/billing imports it, so every image that builds pkg/billing needs these three files.
COPY ./ui/freetier.go ./ui/freetier.go
COPY ./ui/data/free_tier.json ./ui/data/free_tier.json
COPY ./ui/data/plans.json ./ui/data/plans.json
COPY ./seeds ./seeds
COPY ./definitions/trustage ./definitions/trustage
COPY ./definitions/stock-recipes ./definitions/stock-recipes

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
     -ldflags="-s -w \
         -X github.com/pitabwire/frame/version.Repository=${REPOSITORY} \
         -X github.com/pitabwire/frame/version.Version=${VERSION} \
         -X github.com/pitabwire/frame/version.Commit=${REVISION} \
         -X github.com/pitabwire/frame/version.Date=${BUILDTIME}" \
     -o /app/binary ./apps/crawler/cmd

FROM cgr.dev/chainguard/static:latest
LABEL maintainer="Bwire Peter <bwire517@gmail.com>"

USER 65532:65532

EXPOSE 80

ARG REPOSITORY
ARG VERSION
ARG REVISION
ARG BUILDTIME
LABEL org.opencontainers.image.title="Stawi CV Crawler"
LABEL org.opencontainers.image.version=$VERSION
LABEL org.opencontainers.image.revision=$REVISION
LABEL org.opencontainers.image.created=$BUILDTIME
LABEL org.opencontainers.image.source=$REPOSITORY

WORKDIR /
COPY --from=builder /app/binary /crawler
COPY --from=builder /app/apps/crawler/migrations /migrations
COPY --from=builder /app/seeds /seeds
COPY --from=builder /app/definitions/trustage /workflows
# Bundled stock extraction recipes (public API boards). LoadDefault()
# probes /etc/stock-recipes when STOCK_RECIPES_DIR is unset.
COPY --from=builder /app/definitions/stock-recipes /etc/stock-recipes
# Opportunity kinds registry (OPPORTUNITY_KINDS_DIR default); loaded before
# migrate and at runtime.
COPY ./definitions/opportunity-kinds /etc/opportunity-kinds
# Curated employer hosts source discovery checks on every run
# (SOURCE_DISCOVERY_EMPLOYERS_FILE default).
COPY ./definitions/discovery /etc/source-discovery

ENTRYPOINT ["/crawler"]

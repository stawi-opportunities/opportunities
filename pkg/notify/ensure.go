package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"
)

// TemplateAdmin is the subset of NotificationServiceClient used to ensure templates.
// *notificationv1connect client satisfies this in production.
type TemplateAdmin interface {
	TemplateSearch(context.Context, *notificationv1.TemplateSearchRequest) (notificationv1connect.NotificationServiceTemplateSearchClientStream, error)
	TemplateSave(context.Context, *notificationv1.TemplateSaveRequest) (*notificationv1.TemplateSaveResponse, error)
}

// EnsureAll creates any missing opportunities notification templates in
// service-notification. Idempotent: existing names are left as they are.
// When cli is nil, returns an error so setup can fail loudly.
func EnsureAll(ctx context.Context, cli TemplateAdmin, cfg Templates) error {
	return saveAll(ctx, cli, Catalog(cfg), false)
}

// SyncAll saves every SyncCatalog template (the ATS app's job posting
// messages included), replacing the stored copy, so a release that changes
// a template's wording (the product name, say) reaches
// service-notification. The catalog is the source of truth for these
// templates; TemplateSave upserts by name and language. The setup Job runs
// it; runtime only fills gaps (EnsureAll).
func SyncAll(ctx context.Context, cli TemplateAdmin, cfg Templates) error {
	return saveAll(ctx, cli, SyncCatalog(cfg), true)
}

func saveAll(ctx context.Context, cli TemplateAdmin, defs []Definition, replace bool) error {
	if cli == nil {
		return fmt.Errorf("notify: ensure templates: notification client is nil")
	}
	log := util.Log(ctx)
	RegisterTemplates(defs)
	var failed []string
	for _, def := range defs {
		lang := OrDefault(strings.TrimSpace(def.LanguageCode), FallbackLanguage)
		if err := ensureOne(ctx, cli, def, replace); err != nil {
			log.WithError(err).WithField("template", def.Name).WithField("language", lang).Error("notify: ensure template failed")
			failed = append(failed, def.Name+"/"+lang)
			continue
		}
		log.WithField("template", def.Name).WithField("language", lang).Info("notify: template ensured")
	}
	if len(failed) > 0 {
		return fmt.Errorf("notify: failed to ensure %d template(s): %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
}

// ensureOne saves def. Unless replace is set, an existing template of the
// same name is left untouched.
func ensureOne(ctx context.Context, cli TemplateAdmin, def Definition, replace bool) error {
	name := strings.TrimSpace(def.Name)
	if name == "" {
		return fmt.Errorf("empty template name")
	}
	lang := strings.TrimSpace(def.LanguageCode)
	if lang == "" {
		lang = "en"
	}

	if !replace {
		exists, err := templateExists(ctx, cli, name, lang)
		if err != nil {
			// Search may be permission-denied on some environments; attempt save anyway.
			util.Log(ctx).WithError(err).WithField("template", name).
				Warn("notify: template search failed; attempting save")
		} else if exists {
			return nil
		}
	}

	dataMap := make(map[string]any, len(def.Data))
	for k, v := range def.Data {
		dataMap[k] = v
	}
	data, err := structpb.NewStruct(dataMap)
	if err != nil {
		return fmt.Errorf("template %s payload: %w", name, err)
	}
	extraMap := map[string]any{}
	for k, v := range def.Extra {
		extraMap[k] = v
	}
	extraMap["description"] = def.Description
	extraMap["product"] = "opportunities"
	extra, err := structpb.NewStruct(extraMap)
	if err != nil {
		return fmt.Errorf("template %s extra: %w", name, err)
	}

	_, err = cli.TemplateSave(ctx, &notificationv1.TemplateSaveRequest{
		Name:         name,
		LanguageCode: lang,
		Data:         data,
		Extra:        extra,
	})
	if err != nil {
		// Race: another replica created it; treat as success if it now exists.
		if exists2, e2 := templateExists(ctx, cli, name, lang); !replace && e2 == nil && exists2 {
			return nil
		}
		return fmt.Errorf("TemplateSave %s: %w", name, err)
	}
	return nil
}

// hasLanguage reports whether t has content in lang. Search filters a
// template's content by language but still returns the template when it
// has none in that language, so another language's copy is not proof.
// English, the language every template is first saved in, keeps the
// name-only check existing templates were created under.
func hasLanguage(t *notificationv1.Template, lang string) bool {
	if lang == "" || strings.EqualFold(lang, "en") {
		return true
	}
	for _, d := range t.GetData() {
		if strings.EqualFold(d.GetLanguage().GetCode(), lang) {
			return true
		}
	}
	return false
}

// templateExists reports whether name is stored in language lang.
func templateExists(ctx context.Context, cli TemplateAdmin, name, lang string) (bool, error) {
	stream, err := cli.TemplateSearch(ctx, &notificationv1.TemplateSearchRequest{
		Query:        name,
		LanguageCode: lang,
		Count:        50,
		Page:         0,
	})
	if err != nil {
		return false, err
	}
	defer func() { _ = stream.Close() }()

	for {
		msg, err := stream.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return false, err
		}
		for _, t := range msg.GetData() {
			if strings.EqualFold(strings.TrimSpace(t.GetName()), name) && hasLanguage(t, lang) {
				return true, nil
			}
		}
	}

	return false, nil
}

// EnsureFromConfig creates missing templates (matching runtime self-heal).
func EnsureFromConfig(
	ctx context.Context,
	cli notificationv1connect.NotificationServiceClient,
	cfg Templates,
) error {
	return EnsureAll(ctx, cli, cfg)
}

// SyncFromConfig saves every template from the catalog (matching setup Job).
func SyncFromConfig(
	ctx context.Context,
	cli notificationv1connect.NotificationServiceClient,
	cfg Templates,
) error {
	return SyncAll(ctx, cli, cfg)
}

package notify

import (
	"strings"
	"sync"
)

// FallbackLanguage is the language every template this product owns has.
const FallbackLanguage = "en"

// templateLanguages records, per template name, the languages it is
// defined in, from the catalogs (Catalog, IntakeCatalog). Seeded with the
// default template names; a deploy that renames a template registers its
// catalog (RegisterTemplates, done by EnsureAll, SyncAll and
// EnsureDefinitions).
var templateLanguages = seededLanguages()

type languageRegistry struct {
	sync.RWMutex
	byName map[string]map[string]bool
}

func seededLanguages() *languageRegistry {
	r := &languageRegistry{byName: map[string]map[string]bool{}}
	r.add(Catalog(Templates{}))
	r.add(IntakeCatalog("", "", ""))
	return r
}

func (r *languageRegistry) add(defs []Definition) {
	r.Lock()
	defer r.Unlock()
	for _, d := range defs {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			continue
		}
		lang := normLanguage(d.LanguageCode)
		if lang == "" {
			lang = FallbackLanguage
		}
		if r.byName[name] == nil {
			r.byName[name] = map[string]bool{}
		}
		r.byName[name][lang] = true
	}
}

// RegisterTemplates records the languages defs are defined in.
func RegisterTemplates(defs []Definition) { templateLanguages.add(defs) }

// RegisterCatalog records the languages of the catalog cfg names.
func RegisterCatalog(cfg Templates) { RegisterTemplates(Catalog(cfg)) }

// ResolveLanguage is the language to send template in for a recipient who
// prefers preferred (a BCP 47 tag: "sw", "sw-KE"): the preferred language
// when the template is defined in it, else English. A preference is kept
// as is elsewhere; only the language asked of service-notification falls
// back, so a template is never requested in a language it has no text in.
// An empty preference stays empty (service-notification's default).
func ResolveLanguage(template, preferred string) string {
	pref := normLanguage(preferred)
	if pref == "" {
		return ""
	}
	base, _, _ := strings.Cut(pref, "-")
	templateLanguages.RLock()
	defer templateLanguages.RUnlock()
	langs := templateLanguages.byName[strings.TrimSpace(template)]
	switch {
	case langs[pref]:
		return pref
	case langs[base]:
		return base
	default:
		return FallbackLanguage
	}
}

func normLanguage(tag string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
}

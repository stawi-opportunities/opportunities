package locale_test

import (
	"testing"

	"github.com/RadhiFadlillah/whatlanggo"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// The site reads entries the same way (ui/app/src/onboarding/basics.test.ts).
func TestLanguagesIn(t *testing.T) {
	t.Parallel()
	for entry, want := range map[string][]string{
		"English (fluent)": {"en"}, "Kiswahili": {"sw"}, "Swahili, native": {"sw"}, "pt-BR": {"pt"}, "fr": {"fr"},
		"Tagalog": {"tl"}, "Filipino": {"tl"}, "fil": {"tl"}, "tl": {"tl"},
		"nb": {"no"}, "nn": {"no"}, "Norwegian Bokmål": {"no"}, "iw": {"he"},
		"Malay": {"ms"}, "Malayalam": {"ml"}, "Haitian Creole (native)": {"ht"}, "English and French": {"en", "fr"},
		"Kinyarwanda": {"rw"}, "français": {"fr"}, "Cantonese": {"zh"}, "Dholuo": nil, "": nil,
	} {
		require.Equal(t, want, locale.LanguagesIn(entry), entry)
	}
}

// A posting's language is what the detector calls it: every code it may give
// is one a seeker's languages can have.
func TestLanguageCode_DetectedLanguages(t *testing.T) {
	t.Parallel()
	require.Equal(t, "no", locale.LanguageCode("nb"))
	require.Equal(t, "no", locale.LanguageCode("nn"))
	require.Equal(t, "tl", locale.LanguageCode("fil"))
	require.Equal(t, "xx", locale.LanguageCode("xx"))
	require.Empty(t, locale.LanguageCode(""))
	for _, lang := range []whatlanggo.Lang{
		whatlanggo.Tgl, whatlanggo.Bul, whatlanggo.Nob, whatlanggo.Nno, whatlanggo.Aka, whatlanggo.Heb, whatlanggo.Ind,
		whatlanggo.Mya, whatlanggo.Srp, whatlanggo.Pes, whatlanggo.Cmn, whatlanggo.Ces,
	} {
		code := locale.LanguageCode(whatlanggo.LangToStringShort(lang))
		require.Equal(t, []string{code}, locale.LanguagesIn(lang.String()), lang.String())
	}
}

func TestWorkLanguages(t *testing.T) {
	t.Parallel()
	require.Equal(t, []string{"tl"}, locale.WorkLanguages("ph"))
	require.Equal(t, []string{"pt"}, locale.WorkLanguages("BR"))
	require.Empty(t, locale.WorkLanguages("GB"))
	require.Empty(t, locale.WorkLanguages(""))
}

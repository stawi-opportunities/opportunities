package matching

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNotEnglish(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		// Terse English ads without a single function word.
		"Front office officer wanted. Good salary. Accommodation provided. Call today. Two years experience required. Nairobi CBD.": false,
		"Waiter needed urgently. Night shifts. Fast food experience. Immediate start. Westlands.":                                   false,
		"Van driver. Los Angeles. Las Vegas. Own licence. Weekly pay. Targets met.":                                                 false,
		"ER receptionist, IST hours, pro team, N/A":                                                                                 false,
		"We are looking for a receptionist to welcome our guests in Nairobi.":                                                       false,
		"": false,
		// Other languages.
		"Nous cherchons une réceptionniste pour accueillir les clients avec le sourire":  true,
		"Tunatafuta mhudumu wa hoteli kwa ajili ya kazi ya usiku katika mji wa Nakuru":   true,
		"Wir suchen eine Rezeptionistin für unser Hotel mit guten Deutschkenntnissen":    true,
		"Buscamos recepcionista para nuestro hotel con experiencia y buena presencia":    true,
		"Procuramos uma recepcionista para o nosso hotel com experiência em atendimento": true,
		"Wij zoeken een receptionist voor het hotel en je werkt bij ons":                 true,
		"Требуется администратор гостиницы, график два через два":                        true,
		"مطلوب موظف استقبال للعمل في فندق":                                               true,
		"होटल में रिसेप्शनिस्ट चाहिए":                                                    true,
	} {
		require.Equal(t, want, notEnglish(text), text)
	}
}

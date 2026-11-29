package destination

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFromJSONLD_ReadsTheJobPosting(t *testing.T) {
	p := fromJSONLD([]byte(fixture(t, "dest_jsonld.html")), "Senior Backend Engineer")
	require.NotNil(t, p)
	require.Equal(t, MethodJSONLD, p.Method)
	require.Equal(t, "Acme Payments Ltd", p.Company)
	require.Equal(t, "Nairobi", p.City)
	require.Equal(t, "KE", p.Country)
	require.Equal(t, "KES", p.Currency)
	require.InDelta(t, 300000, p.SalaryMin, 0.1)
	require.NotNil(t, p.Deadline)
	require.Contains(t, p.DescriptionHTML, "<li>5+ years of Go</li>")
}

func TestFromMicrodata_ReadsSchemaOrgMarkup(t *testing.T) {
	_, d := fixturePage(t, "https://careers.acme.example/jobs/1", "dest_microdata.html", 200, nil)
	p := fromMicrodata(d)
	require.NotNil(t, p)
	require.Equal(t, "Senior Backend Engineer", p.Title)
	require.Equal(t, "Acme Payments", p.Company)
	require.Equal(t, "KE", p.Country, "country names are mapped to ISO-2")
	require.NotNil(t, p.Deadline)
	require.NotContains(t, p.DescriptionHTML, "<img", "tracking pixels are stripped")
	require.NotContains(t, p.DescriptionHTML, "alert(1)")
}

func TestFromReadable_TakesTheMainContent(t *testing.T) {
	_, d := fixturePage(t, "https://careers.acme.example/jobs/1", "dest_readable.html", 200, nil)
	p := fromReadable(d)
	require.NotNil(t, p)
	require.Equal(t, MethodReadable, p.Method)
	require.Contains(t, p.DescriptionText(), "payment services")
	require.NotContains(t, p.DescriptionText(), "we use cookies", "footer boilerplate is not the job")
}

func TestCleanDescription(t *testing.T) {
	in := `<div style="color:red" onclick="x()"><p>Build payments.</p><script>steal()</script>` +
		`<img src="https://t.example/pixel.gif"><iframe src="https://ads.example"></iframe>` +
		`<p>Read <a href="https://acme.example/benefits?utm_source=board&id=4">our benefits</a></p>` +
		`<p>Share this job</p><p>Apply now</p><p> </p></div>`
	out := cleanDescription(in)
	require.Contains(t, out, "<p>Build payments.</p>")
	for _, bad := range []string{"<script", "steal", "<img", "<iframe", "onclick", "style=", "utm_source", "Share this job", "Apply now"} {
		require.NotContains(t, out, bad)
	}
	require.Contains(t, out, `href="https://acme.example/benefits?id=4"`)
	require.Contains(t, out, `rel="nofollow`)

	require.Equal(t, "", cleanDescription("   "))
	esc := cleanDescription("&lt;p&gt;Escaped &amp;amp; fine&lt;/p&gt;")
	require.True(t, strings.HasPrefix(esc, "<p>"), esc)
	require.Contains(t, cleanDescription("Plain **markdown** text"), "<strong>markdown</strong>")
}
